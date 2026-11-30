package routerd

import (
	"errors"
	"strings"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	"nmb/internal/status"
	"nmb/internal/web/lite"
)

// The actions of the web page (package RT-WEB-2; docs/briefs/RT-WEB-2.md): start and stop a speed
// test, change eight speed settings. They run on the web connection's goroutine and never call
// into the daemon's loop (measuring comes first): the runner's methods are safe from any
// goroutine, the settings are read fresh by the action itself, and the loop only reads this
// file's counters and takes its queued audit lines at its tick (webTick).
//
// What bounds them (brief D8), all on the monotonic clock:
//   - one action at a time: a second one while the first is in work is refused (busy). So at most
//     one web goroutine can wait on the data stick, however many clients ask.
//   - settings: at least settingsGap between accepted changes, at most settingsPerHour in an hour.
//   - tests: none while a test the page started is not done, at least testGap after its end, at
//     most testsPerHour in an hour; a stop at most once in stopGap.
//
// The order of a save's checks: the rate, root's switch, the form, every value, the stick, the
// password, the write. Nothing before the password costs a hash, and nothing is written before
// the password is right.

const (
	settingsGap     = 10 * time.Second
	settingsPerHour = 12
	testGap         = 60 * time.Second
	testsPerHour    = 6
	stopGap         = 5 * time.Second
	actionWindow    = time.Hour
	// webJobsKept: the stop cancels the last tests the page started, never another one.
	webJobsKept = 4
	// auditQueue bounds the audit lines that wait for the loop; a line over it is counted.
	auditQueue = 8
)

// The states of the page's newest test.
const (
	jobStateQueued  = "queued"
	jobStateRunning = "running"
	jobStateDone    = "done"
)

// actAnswer is one action's outcome inside this file.
type actAnswer = lite.ActionAnswer

// webActions is lite.Actions for the daemon.
type webActions struct {
	clk   clock.Clock
	conf  func() speedconf.Settings // root's file and the override, read fresh
	file  WebSettings
	table *speedconf.WebTable
	run   jobRunner // nil: the build has no runner

	mu       sync.Mutex // guards the fields below; never held during a read, a write or a hash
	busy     bool
	changes  rate
	tests    rate
	stops    rate
	jobs     []int64 // the tests the page started, newest first, at most webJobsKept
	jobState string  // the newest one's state as last seen: queued, running or done
	doneAt   clock.Mono
	publish  bool // the record changed: one publish at the next tick
	lines    []record
	dropped  int64
	nChanges int64
	nTests   int64
	nRefused int64
}

func newWebActions(clk clock.Clock, conf func() speedconf.Settings, file WebSettings, run jobRunner) *webActions {
	return &webActions{clk: clk, conf: conf, file: file, table: speedconf.NewWebTable(file.Limits), run: run,
		changes: rate{gap: settingsGap, most: settingsPerHour}, tests: rate{gap: testGap, most: testsPerHour}, stops: rate{gap: stopGap}}
}

// Fields are the settings form's field names (lite.Actions).
func (a *webActions) Fields() []string { return a.table.Fields() }

// no is a counted refusal with a code.
func (a *webActions) no(code string) *actAnswer { return a.refused(&actAnswer{Code: code}) }

// refused counts a refusal.
func (a *webActions) refused(ans *actAnswer) *actAnswer {
	a.mu.Lock()
	a.nRefused++
	a.publish = true
	a.mu.Unlock()
	return ans
}

// limited is the refusal of a rate limit that still has wait to go, or nil when it has none.
func (a *webActions) limited(wait time.Duration) *actAnswer {
	if wait <= 0 {
		return nil
	}
	return a.refused(&actAnswer{Code: lite.ActRateLimited, Retry: wait})
}

// do runs one action: it takes the one place of an action in work, asks pre (the action's rate
// limit, which needs no file), reads the settings fresh and checks root's switch; need is the
// least [web] actions word the action needs. A request refused as busy or by its rate costs no
// file access and no hash.
func (a *webActions) do(need string, pre func() *actAnswer, fn func(conf *speedconf.Settings) *actAnswer) actAnswer {
	a.mu.Lock()
	if a.busy {
		a.nRefused++
		a.mu.Unlock()
		return actAnswer{Code: lite.ActBusy, Retry: time.Second}
	}
	a.busy = true
	a.mu.Unlock()
	defer a.done()
	if pre != nil {
		if no := pre(); no != nil {
			return *no
		}
	}
	conf := a.conf()
	if got := conf.Web.Actions; got != speedconf.ActionsAll && got != need {
		return *a.no(lite.ActActionsOff)
	}
	return *fn(&conf)
}

// done frees the place of the action in work.
func (a *webActions) done() {
	a.mu.Lock()
	a.busy = false
	a.mu.Unlock()
}

// changeLimit is the settings' rate limit: nil when a change may be accepted.
func (a *webActions) changeLimit() *actAnswer {
	a.mu.Lock()
	wait := a.changes.wait(a.clk.Mono())
	a.mu.Unlock()
	return a.limited(wait)
}

// settingsBody is the answer of GET /api/settings and of an accepted change.
type settingsBody struct {
	Actions string `json:"actions"`
	// WebSettings is the override's state (speedconf's Override* states), Code why it is refused.
	WebSettings string               `json:"web_settings"`
	Code        string               `json:"web_settings_code,omitempty"`
	Values      []speedconf.WebValue `json:"values"`
}

func (a *webActions) body(conf *speedconf.Settings) *actAnswer {
	return &actAnswer{Body: settingsBody{Actions: conf.Web.Actions, WebSettings: conf.Override.State,
		Code: conf.Override.Code, Values: a.table.View(conf)}}
}

// Settings is GET /api/settings (lite.Actions).
func (a *webActions) Settings() lite.ActionAnswer {
	return a.do(speedconf.ActionsAll, nil, a.body)
}

// checkFields checks every field of a save against the table and root's locks. It returns the
// canonical values, or the refusal of the first bad field (nothing is clamped, nothing kept).
func (a *webActions) checkFields(conf *speedconf.Settings, fields []lite.Field) (map[string]string, *actAnswer) {
	if len(fields) == 0 {
		return nil, a.no(lite.ActBadForm)
	}
	values := map[string]string{}
	for _, f := range fields {
		canon, code := a.table.Check(f.Name, f.Value)
		if code == "" && a.table.Locked(f.Name, conf) {
			code = speedconf.CodeLockedByFile
		}
		if code != "" {
			return nil, a.refused(&actAnswer{Code: lite.ActInvalid, Field: f.Name, Reason: code})
		}
		values[f.Name] = canon
	}
	return values, nil
}

// allowed is the last two checks before a write: the stick is there, and the password is right.
// It returns the override's current values; a file that is missing or refused (damaged, foreign)
// counts as empty: the change replaces it.
func (a *webActions) allowed(confirm lite.Confirm) (map[string]string, *actAnswer) {
	raw, err := a.file.Read()
	if errors.Is(err, speedconf.ErrNoStick) {
		return nil, a.no(lite.ActNoStick)
	}
	values, code := a.table.Parse(raw)
	if err != nil || code != "" {
		values = map[string]string{}
	}
	if got := confirm(); got.Result != lite.LoginOK {
		return nil, a.refused(&actAnswer{Login: &got})
	}
	return values, nil
}

// Save changes settings (lite.Actions).
func (a *webActions) Save(fields []lite.Field, confirm lite.Confirm) lite.ActionAnswer {
	return a.do(speedconf.ActionsAll, a.changeLimit, func(conf *speedconf.Settings) *actAnswer {
		values, no := a.checkFields(conf, fields)
		if no != nil {
			return no
		}
		keep, no := a.allowed(confirm)
		if no != nil {
			return no
		}
		line := record{level: levelInfo, event: "web_settings_changed", msg: "speed settings changed from the web page"}
		var changed []string
		for _, v := range a.table.View(conf) {
			canon, ok := values[v.Field]
			if !ok || canon == v.Value {
				continue // not sent, or the effective value already
			}
			keep[v.Field] = canon
			changed = append(changed, v.Field)
			if !a.table.Personal(v.Field) { // never the server's address
				line.values = append(line.values, kv{v.Field, canon})
			}
		}
		if len(changed) == 0 {
			return a.body(conf) // nothing to write
		}
		line.values = append([]kv{{"keys", strings.Join(changed, ",")}}, line.values...)
		return a.stored(a.file.write(a.table.Encode(keep)), line)
	})
}

// stored ends a change: a failed write is the refusal, a written one is counted, queues its
// audit line (the names of the changed fields and the new values of those that are not personal
// data; never the password or the token) and answers with the settings read back.
func (a *webActions) stored(err error, line record) *actAnswer {
	switch {
	case errors.Is(err, speedconf.ErrNoStick):
		return a.no(lite.ActNoStick)
	case err != nil:
		return a.no(lite.ActStoreFailed)
	}
	a.mu.Lock()
	a.changes.add(a.clk.Mono())
	a.nChanges++
	a.audit(line)
	a.mu.Unlock()
	conf := a.conf()
	return a.body(&conf)
}

// audit queues a line for the loop; mu is held.
func (a *webActions) audit(line record) {
	a.publish = true
	if len(a.lines) >= auditQueue {
		a.dropped++
		return
	}
	a.lines = append(a.lines, line)
}

// Reset removes every setting made from the page (lite.Actions).
func (a *webActions) Reset(confirm lite.Confirm) lite.ActionAnswer {
	return a.do(speedconf.ActionsAll, a.changeLimit, func(*speedconf.Settings) *actAnswer {
		if _, no := a.allowed(confirm); no != nil {
			return no
		}
		return a.stored(a.file.remove(), record{level: levelInfo, event: "web_settings_reset", msg: "speed settings of the web page removed"})
	})
}

// webRunBody is the answer of an accepted start.
type webRunBody struct {
	JobID  int64 `json:"job_id"`
	Queued bool  `json:"queued"`
}

// Run starts a speed test (lite.Actions). The runner takes the measurement lock or a queue place
// before this returns (KF-0387), and the page's own limit holds while this action has the one
// place in work: two requests in the same instant give one job.
func (a *webActions) Run() lite.ActionAnswer {
	if a.run == nil {
		return *a.no(lite.ActUnavailable)
	}
	return a.do(speedconf.ActionsTest, a.runLimit, func(*speedconf.Settings) *actAnswer {
		id, queued, err := a.run.SubmitFrom(budget.OriginWeb)
		switch {
		case errors.Is(err, runner.ErrNotConfigured):
			return a.no(lite.ActNotConfigured)
		case errors.Is(err, runner.ErrQueueFull):
			return a.no(lite.ActQueueFull)
		case err != nil:
			return a.no(lite.ActUnavailable)
		}
		a.mu.Lock()
		a.jobs = append([]int64{id}, a.jobs[:min(len(a.jobs), webJobsKept-1)]...)
		a.jobState = jobStateRunning
		if queued {
			a.jobState = jobStateQueued
		}
		a.nTests++
		a.tests.add(a.clk.Mono())
		a.audit(record{level: levelInfo, event: "web_test_started", msg: "speed test started from the web page", values: []kv{{"job_id", id}}})
		a.mu.Unlock()
		return &actAnswer{Accepted: lite.ActAccepted, Body: webRunBody{JobID: id, Queued: queued}}
	})
}

// runLimit is the tests' limit: none while a test of the page is not done, testGap after its
// end, testsPerHour in an hour.
func (a *webActions) runLimit() *actAnswer {
	a.mu.Lock()
	now := a.clk.Mono()
	state := a.watchJob()
	wait := a.tests.wait(now)
	if state == jobStateDone {
		wait = max(wait, testGap-now.Sub(a.doneAt))
	}
	a.mu.Unlock()
	if state != "" && state != jobStateDone {
		return a.no(lite.ActAlreadyAsked)
	}
	return a.limited(wait)
}

// watchJob looks at the page's newest test and notes when it is seen done ("": none was
// started); mu is held. A job the runner no longer knows is done.
func (a *webActions) watchJob() string {
	if len(a.jobs) == 0 || a.jobState == jobStateDone {
		return a.jobState
	}
	state := jobStateDone
	if v, ok := a.run.Job(a.jobs[0]); ok && (v.State == jobStateQueued || v.State == jobStateRunning) {
		state = v.State
	}
	if state != a.jobState {
		a.publish = true
	}
	if a.jobState = state; state == jobStateDone {
		a.doneAt = a.clk.Mono()
	}
	return state
}

// stopBody is the answer of a stop.
type stopBody struct {
	Stopped []int64 `json:"stopped"`
}

// Stop cancels the tests the page started that are not done (lite.Actions); never another job:
// a session cannot cancel a scheduled test or one started over ssh.
func (a *webActions) Stop() lite.ActionAnswer {
	if a.run == nil {
		return *a.no(lite.ActUnavailable)
	}
	return a.do(speedconf.ActionsTest, a.stopLimit, func(*speedconf.Settings) *actAnswer {
		a.mu.Lock()
		jobs := append([]int64(nil), a.jobs...)
		a.mu.Unlock()
		stopped := []int64{}
		for _, id := range jobs {
			stopped = append(stopped, a.run.Stop(id)...)
		}
		if len(stopped) > 0 {
			a.mu.Lock()
			a.audit(record{level: levelInfo, event: "web_test_stopped", msg: "speed test stopped from the web page"})
			a.mu.Unlock()
		}
		return &actAnswer{Body: stopBody{Stopped: stopped}}
	})
}

// stopLimit: a stop at most once in stopGap (asked for, not only accepted).
func (a *webActions) stopLimit() *actAnswer {
	a.mu.Lock()
	now := a.clk.Mono()
	wait := a.stops.wait(now)
	if wait <= 0 {
		a.stops.add(now)
	}
	a.mu.Unlock()
	return a.limited(wait)
}

// tick is the loop's share: the queued audit lines, how many were dropped, and whether the
// record must be published at the next tick (a test of the page is not done, or something
// changed since the last tick).
func (a *webActions) tick() (lines []record, dropped int64, dirty bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	state := ""
	if a.run != nil {
		state = a.watchJob()
	}
	lines, dropped, dirty = a.lines, a.dropped, a.publish || (state != "" && state != jobStateDone)
	a.lines, a.dropped, a.publish = nil, 0, false
	return lines, dropped, dirty
}

// members are the actions' members of the status record: codes and counts.
func (a *webActions) members() []status.Member {
	a.mu.Lock()
	defer a.mu.Unlock()
	var m []status.Member
	add := func(name string, n int64) {
		if n > 0 {
			m = append(m, status.Member{Name: name, Value: min(n, maxFigure)})
		}
	}
	add("web_settings_changes", a.nChanges)
	add("web_tests_started", a.nTests)
	add("web_action_refused", a.nRefused)
	if len(a.jobs) > 0 {
		add("web_job_id", a.jobs[0])
		m = append(m, status.Member{Name: "web_job_state", Value: a.jobState})
	}
	return m
}
