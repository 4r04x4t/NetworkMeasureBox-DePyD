//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/ooni"
	"nmb/internal/oonisvc"
	"nmb/internal/routerd"
	"nmb/internal/speed/cron"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
	"nmb/internal/web/api/events"
	"nmb/internal/web/api/ooniweb"
	"nmb/internal/web/server"
)

// OONI's runs (package M-13): the page's run and the weekly schedule. nmbd decides (the owner's
// consent, ooni.schedule_cron) and asks nmb-ooni.service; it follows each run it started
// until the run's record is written, then writes one event row (kind ooni_run).
const (
	keyOONICron   = "ooni.schedule_cron"
	ooniTick      = time.Minute      // the schedule is checked every minute
	ooniFollow    = 30 * time.Second // a started run is asked about this often
	ooniFollowMax = 3 * time.Hour    // a run is followed at most this long (the service's bound is 2 h)
	eventOONIRun  = "ooni_run"
	// ooniHoldMax is how long a due run waits for a speed test to end (package OPENS-1 item 3); a
	// run still held then is skipped until next week with an ooni_run event, outcome skipped_busy.
	ooniHoldMax    = 30 * time.Minute
	outcomeSkipped = "skipped_busy"
)

// ooniConf reads [ooni] at every use: root's nmb.conf, the box settings file over it, each
// value checked by its row; a refused value is the default.
type ooniConf struct {
	src  speedconf.Source
	box  boxConf
	keys *schema.Table
}

func (o ooniConf) values() map[string]string {
	vals := map[string]string{}
	if v, code := speedconf.SectionValues(o.src, "ooni", []string{"schedule_cron"}); code == "" {
		for k, text := range v {
			vals["ooni."+k] = text
		}
	}
	for k, v := range o.box.stored() {
		if k == keyOONICron {
			vals[k] = v
		}
	}
	return vals
}

func (o ooniConf) spec() (cron.Spec, bool) {
	text := autoConf{keys: o.keys}.checked(o.values(), keyOONICron)
	s, err := cron.Parse(strings.TrimSpace(text))
	return s, err == nil
}

// ooniRuns is the run side: asking the service, the schedule and following runs.
type ooniRuns struct {
	clk     clock.Clock
	spec    func() (cron.Spec, bool)
	consent func() (ooni.Consent, bool)
	ask     func(req oonisvc.Request) (oonisvc.Response, error)
	reports ooni.Folder
	event   func(e store.Event)
	stored  ooniweb.Stored // the history store's table; nil: none
	// speedBusy tells whether a speed test runs or waits (runner.Busy); nil: none.
	speedBusy func() bool

	running atomic.Bool // a run nmbd started or follows is in progress (the speed schedule's gate)

	mu   sync.Mutex
	last time.Time // the schedule's last check
	held time.Time // a due run waiting for a speed test to end, until this time; zero: none
}

// Running is the heavy-job gate of the speed schedule: an OONI run is in progress.
func (o *ooniRuns) Running() bool { return o.running.Load() }

func (o *ooniRuns) next() (time.Time, bool) {
	s, ok := o.spec()
	if !ok {
		return time.Time{}, false
	}
	now := o.clk.Wall()
	return s.Next(now, now.Location())
}

// tick checks the schedule now and again after ooniTick.
func (o *ooniRuns) tick() {
	o.check(o.clk.Wall())
	o.clk.AfterFunc(ooniTick, o.tick)
}

// check runs the weekly slot when it came due since the last check: only with the owner's
// valid consent (ooni.enabled is not read: the consent is the owner's switch), the scheduled groups, upload only with the upload consent.
func (o *ooniRuns) check(now time.Time) {
	o.mu.Lock()
	prev := o.last
	o.last = now
	held := o.held
	o.mu.Unlock()
	due := !held.IsZero()
	if s, ok := o.spec(); ok && !due {
		next, on := s.Next(prev, now.Location())
		due = on && !next.After(now)
	}
	if due {
		o.scheduled(now)
	}
}

// scheduled starts the due run, or holds it while a speed test runs (never beside one).
func (o *ooniRuns) scheduled(now time.Time) {
	c, ok := o.consent()
	if !ok || !o.gateFree(now) {
		return
	}
	r, err := o.ask(oonisvc.Request{Op: oonisvc.OpRun, Groups: ooni.ScheduledGroups(), Upload: c.Upload})
	if err == nil && r.Refused == "" && r.RunID != "" {
		o.follow(r.RunID)
	}
}

// gateFree: no speed test runs. Otherwise the run is held up to ooniHoldMax, then skipped with
// its event.
func (o *ooniRuns) gateFree(now time.Time) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.speedBusy == nil || !o.speedBusy() {
		o.held = time.Time{}
		return true
	}
	switch {
	case o.held.IsZero():
		o.held = now.Add(ooniHoldMax)
	case now.After(o.held):
		o.held = time.Time{}
		b, _ := json.Marshal(map[string]any{"outcome": outcomeSkipped}) // plain types
		o.event(store.Event{TS: o.clk.Wall(), Severity: "warn", Source: "ooni", Kind: eventOONIRun, Params: b})
	}
	return false
}

// follow asks about the run until it is no longer the one in progress, then writes its event.
func (o *ooniRuns) follow(id string) {
	o.running.Store(true)
	until := o.clk.Wall().Add(ooniFollowMax)
	var check func()
	check = func() {
		r, err := o.ask(oonisvc.Request{Op: oonisvc.OpStatus})
		if (err != nil || r.Running == id) && o.clk.Wall().Before(until) {
			o.clk.AfterFunc(ooniFollow, check)
			return
		}
		o.record(id)
	}
	o.clk.AfterFunc(ooniFollow, check)
}

// record writes the run's event row: its outcome and counts (no input, no address).
func (o *ooniRuns) record(id string) {
	defer o.running.Store(false)
	params := map[string]any{"id": id, "outcome": "unknown"}
	sev := "warn"
	runs, _ := o.reports.Runs(20)
	for _, run := range runs {
		if run.ID != id {
			continue
		}
		params["outcome"], params["groups"] = run.Outcome, run.Groups
		if ms, err := o.reports.Measurements(run); err == nil {
			if o.stored != nil {
				_ = o.stored.Fill(context.Background(), run, ms) // the page reads them again if refused
			}
			s := ooni.Summarize(ms)
			params["measurements"], params["anomalies"], params["failed"] = s.Total, s.Anomalies, s.Failed
			if run.Outcome == ooni.RunOK && s.Anomalies == 0 {
				sev = "info"
			}
		}
	}
	b, _ := json.Marshal(params) // plain types
	o.event(store.Event{TS: o.clk.Wall(), Severity: sev, Source: "ooni", Kind: eventOONIRun, Params: b})
}

// ooniArea registers OONI's routes and starts the schedule.
func (p Places) ooniArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		st := rtrState{o: StateOpener{Open: p.openState, Rule: p.fileRule(), Root: p.StateRoot}}
		conf := ooniConf{src: p.speedconfSource(), box: boxConf{p}, keys: schema.Load()}
		o := &ooniRuns{clk: clk, spec: conf.spec,
			consent: func() (ooni.Consent, bool) { return OONIConsent(st) },
			ask: func(req oonisvc.Request) (oonisvc.Response, error) {
				ctx, cancel := clk.WithTimeout(context.Background(), ooniAskBound)
				defer cancel()
				return oonisvc.Send(ctx, oonisvc.SocketPath, req)
			},
			reports: ooni.Folder{Path: ooni.ReportsDir}, event: func(store.Event) {}, last: clk.Wall()}
		if gp.Runner != nil { // the heavy-job lock both ways (OPENS-1 item 3)
			o.speedBusy = gp.Runner.Busy
			gp.Runner.SetHeavy(o.Running)
		}
		if db := historyOf(gp); db != nil {
			o.event = func(e store.Event) { _, _ = db.AddEvent(context.Background(), e) }
			o.stored = ooniStore{db: db, clk: clk}
		}
		a, err := ooniweb.New(ooniweb.Deps{Consent: o.consent, Next: o.next, Ask: o.ask,
			Reports: o.reports, Stored: o.stored, Started: o.follow, Audit: gp.Audit})
		if err != nil {
			return err
		}
		if err := a.Register(srv); err != nil {
			return err
		}
		clk.AfterFunc(ooniTick, o.tick)
		return nil
	}
}

// ooniListDays bounds the ooni_run rows the events list reads (13 weekly runs).
const ooniListDays = 90

// ooniEventsOf reads the ooni_run rows of the last ooniListDays for the events list (OPENS-1
// item 3); the scan stops after 1<<14 rows.
func ooniEventsOf(st *sqlite.Store, clk clock.Clock) events.EventRows {
	return func(ctx context.Context) ([]store.Event, error) {
		now := clk.Wall()
		var out []store.Event
		var cur store.Cursor
		for seen := 0; seen < 1<<14; {
			p, err := st.Events(ctx, now.AddDate(0, 0, -ooniListDays), now.Add(time.Minute), cur, store.MaxPage)
			if err != nil {
				return nil, err
			}
			seen += len(p.Rows)
			out = appendOONI(out, p.Rows)
			if p.Next == "" {
				break
			}
			cur = p.Next
		}
		return out, nil
	}
}

func appendOONI(out, rows []store.Event) []store.Event {
	for _, e := range rows {
		if e.Kind == eventOONIRun {
			out = append(out, e)
		}
	}
	return out
}
