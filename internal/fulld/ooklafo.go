//go:build !router

package fulld

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/obs/log"
	"nmb/internal/speed/ookla"
)

// Ookla server failover (OOKLA-FAILOVER; owner 2026-12-04). The owner's fallback list (up to 5
// ids) and the "then automatic" switch are the file ookla-fallback.json of the daemon's state
// folder, written by the automation page (POST /api/automation/ookla_fallback): not nmb.conf
// keys, so the router build's key table stays as it is. Each run's tries (ookla.Report) update
// the health of every id (last success, last failure, failures in a row; at most healthMax
// ids, kept in ookla-health.json), the log event ookla_server_fallback, and the count of runs
// in a row whose chosen server failed on its side; at goneRuns the event ookla_server_gone and
// the status member speed_ookla_server_gone (the dashboard's note, the bot's alert). Ookla's
// interval stays honoured: a run with extra starts moves the next scheduled one on by one more
// safe interval per extra start.
const (
	foFile     = "ookla-fallback.json"
	healthFile = "ookla-health.json"
	healthMax  = 32
	goneRuns   = 3
	foBytes    = 4 << 10
)

// FoConf is the owner's fallback setting.
type FoConf struct {
	IDs  []uint32 `json:"ids"`
	Auto bool     `json:"auto"`
}

// ServerHealth is one id's record.
type ServerHealth struct {
	ID         uint32 `json:"id"`
	LastOKMs   int64  `json:"last_ok_ms,omitempty"`
	LastFailMs int64  `json:"last_fail_ms,omitempty"`
	Fails      int    `json:"fails"` // failures in a row
}

// State is "ok", "failing" or "unknown".
func (h ServerHealth) State() string {
	switch {
	case h.Fails > 0:
		return "failing"
	case h.LastOKMs > 0:
		return "ok"
	}
	return "unknown"
}

type healthFileT struct {
	Servers     []ServerHealth `json:"servers"`
	ChosenFails int            `json:"chosen_fails"`
	Gone        uint32         `json:"gone,omitempty"`
	Debt        int            `json:"debt,omitempty"`
}

// ooklaFO is the daemon's one failover state.
type ooklaFO struct {
	st  StateOpener
	clk clock.Clock
	lg  *log.Logger
	mu  sync.Mutex
	h   *healthFileT
}

// newFailover is the daemon's one failover state on the state folder st; lg nil: no events.
func newFailover(st StateOpener, lg *log.Logger) *ooklaFO {
	return &ooklaFO{st: st, clk: clock.New(nil, nil), lg: lg}
}

// ValidFoConf checks the form: at most 5 ids, each 1..2^31-1, none twice.
func ValidFoConf(c FoConf) bool {
	if len(c.IDs) > ookla.MaxFallback {
		return false
	}
	for i, id := range c.IDs {
		if id < 1 || id > 1<<31-1 || slices.Contains(c.IDs[:i], id) {
			return false
		}
	}
	return true
}

// Conf is the owner's setting; none or unreadable: no list, automatic on (the default).
func (f *ooklaFO) Conf() FoConf {
	c := FoConf{Auto: true, IDs: []uint32{}}
	if f.st.Open == nil {
		return c
	}
	b, ok := rtrState{o: f.st}.Read(foFile)
	if !ok || len(b) > foBytes {
		return c
	}
	var got FoConf
	if json.Unmarshal(b, &got) != nil || !ValidFoConf(got) {
		return c
	}
	if got.IDs == nil {
		got.IDs = []uint32{}
	}
	return got
}

// SetConf writes the owner's setting.
func (f *ooklaFO) SetConf(c FoConf) error {
	if f.st.Open == nil {
		return errors.New("fulld: no state folder")
	}
	b, _ := json.Marshal(c) // plain types
	return rtrState{o: f.st}.Write(foFile, b)
}

func (f *ooklaFO) loadLocked() *healthFileT {
	if f.h != nil {
		return f.h
	}
	f.h = &healthFileT{}
	if f.st.Open == nil {
		return f.h
	}
	if b, ok := (rtrState{o: f.st}).Read(healthFile); ok && len(b) <= 64<<10 {
		var got healthFileT
		if json.Unmarshal(b, &got) == nil && len(got.Servers) <= healthMax {
			f.h = &got
		}
	}
	return f.h
}

func (f *ooklaFO) saveLocked() {
	if f.st.Open == nil {
		return
	}
	b, _ := json.Marshal(f.h)
	_ = rtrState{o: f.st}.Write(healthFile, b) // memory still holds it
}

// Health is every remembered id's record.
func (f *ooklaFO) Health() []ServerHealth {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.loadLocked().Servers)
}

// Gone is the chosen id that failed goneRuns runs in a row; 0: none.
func (f *ooklaFO) Gone() uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadLocked().Gone
}

// Debt is the extra starts of the newest run (the next scheduled run waits that many intervals more).
func (f *ooklaFO) Debt() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadLocked().Debt
}

// Report takes one run's tries for the chosen id.
func (f *ooklaFO) Report(chosen uint32, r ookla.Report) {
	if len(r.Tries) == 0 {
		return
	}
	now := f.clk.Wall().UnixMilli()
	f.mu.Lock()
	h := f.loadLocked()
	for i, t := range r.Tries {
		if t.ID == 0 {
			continue
		}
		ok := i == len(r.Tries)-1 && r.Measured
		f.note(h, t.ID, ok, now)
	}
	first := r.Tries[0]
	chosenFailed := chosen != 0 && first.ID == chosen && (len(r.Tries) > 1 || first.Class == ookla.ClassServerNotFound)
	switch {
	case chosenFailed:
		h.ChosenFails++
	case chosen != 0 && first.ID == chosen && r.Measured:
		h.ChosenFails, h.Gone = 0, 0
	}
	newlyGone := h.ChosenFails >= goneRuns && h.Gone != chosen
	if newlyGone {
		h.Gone = chosen
	}
	h.Debt = len(r.Tries) - 1
	f.saveLocked()
	f.mu.Unlock()
	f.logReport(chosen, r, newlyGone)
}

// logReport logs a fallback to another server and a chosen server newly counted as gone.
func (f *ooklaFO) logReport(chosen uint32, r ookla.Report, newlyGone bool) {
	lg := f.lg
	if lg == nil {
		return
	}
	first := r.Tries[0]
	if len(r.Tries) > 1 {
		last := r.Tries[len(r.Tries)-1]
		lg.Info("ookla_server_fallback", "the chosen Ookla server failed; another was used",
			log.Str("from", strconv.FormatUint(uint64(first.ID), 10)), log.Str("to", strconv.FormatUint(uint64(last.ID), 10)),
			log.Str("reason", string(first.Class)), log.Bool("measured", r.Measured))
	}
	if newlyGone {
		lg.Warn("ookla_server_gone", "the chosen Ookla server failed in 3 runs in a row",
			log.Str("server_id", strconv.FormatUint(uint64(chosen), 10)))
	}
}

// oldestServer is the index of the record seen longest ago (ok or failed).
func oldestServer(xs []ServerHealth) int {
	old := 0
	for j, s := range xs {
		if max(s.LastOKMs, s.LastFailMs) < max(xs[old].LastOKMs, xs[old].LastFailMs) {
			old = j
		}
	}
	return old
}

// note updates one id's record; the oldest record goes when healthMax are kept.
func (f *ooklaFO) note(h *healthFileT, id uint32, ok bool, now int64) {
	i := slices.IndexFunc(h.Servers, func(s ServerHealth) bool { return s.ID == id })
	if i < 0 {
		if len(h.Servers) >= healthMax {
			old := oldestServer(h.Servers)
			h.Servers = slices.Delete(h.Servers, old, old+1)
		}
		h.Servers = append(h.Servers, ServerHealth{ID: id})
		i = len(h.Servers) - 1
	}
	s := &h.Servers[i]
	if ok {
		s.LastOKMs, s.Fails = now, 0
	} else {
		s.LastFailMs = now
		s.Fails = min(s.Fails+1, 1000)
	}
}

// interval is Ookla's least time between scheduled runs, one more per extra start of the newest run.
func (f *ooklaFO) interval(base time.Duration) time.Duration {
	return base * time.Duration(1+min(f.Debt(), ookla.MaxTries-1))
}

// stateOpener is the daemon's state folder with its file rule.
func (p Places) stateOpener() StateOpener {
	return StateOpener{Open: p.openState, Rule: p.fileRule(), Root: p.StateRoot}
}
