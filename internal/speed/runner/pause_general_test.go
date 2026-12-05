//go:build !router

package runner

import (
	"context"
	"sync"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	tclock "nmb/internal/testbed/clock"
)

// memPauses is a PauseStore in memory that outlives a runner (a restart).
type memPauses struct {
	mu sync.Mutex
	m  map[string]PauseRecord
}

func (p *memPauses) Load(code string) (PauseRecord, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.m[code]
	return r, ok
}

func (p *memPauses) Save(code string, r PauseRecord) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[string]PauseRecord{}
	}
	p.m[code] = r
	return nil
}

func refusing(retry time.Duration) func(context.Context, speed.Request) (speed.Result, error) {
	return func(context.Context, speed.Request) (speed.Result, error) {
		return speed.Result{Reason: "refused", Refused: &speed.Refused{Service: "librespeed", RetryAfter: retry}}, nil
	}
}

// M-10 D-09: a refusal pauses the engine 30 min (no Retry-After); a person's test in the pause
// is one skipped row with engine_paused and no start; after the pause it runs again.
func TestRefusalPausesEngine(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.ls.set(refusing(0))
	m.personEngine("librespeed")
	m.personEngine("librespeed")
	rows := m.rows()
	if len(m.ls.calls()) != 1 || len(rows) != 2 || str(rows[1].ReasonCode) != string(ReasonEnginePaused) {
		t.Fatalf("calls %d rows %s", len(m.ls.calls()), engines(rows))
	}
	m.clk.Advance(29 * time.Minute)
	m.personEngine("librespeed")
	if len(m.ls.calls()) != 1 {
		t.Fatal("started inside the pause")
	}
	m.clk.Advance(2 * time.Minute)
	m.personEngine("librespeed")
	if len(m.ls.calls()) != 2 {
		t.Fatal("not started after the pause")
	}
}

// CR-2: Retry-After is honoured exactly, beyond 4 h too.
func TestRetryAfterHonouredExactly(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.ls.set(refusing(5 * time.Hour))
	m.personEngine("librespeed")
	m.clk.Advance(4*time.Hour + 59*time.Minute)
	m.personEngine("librespeed")
	if len(m.ls.calls()) != 1 {
		t.Fatal("Retry-After cut")
	}
	m.clk.Advance(2 * time.Minute)
	m.personEngine("librespeed")
	if len(m.ls.calls()) != 2 {
		t.Fatal("not started after Retry-After")
	}
}

// D-09: 30 min doubling per refusal in a row, at most 4 h.
func TestPauseDoubles(t *testing.T) {
	for n, want := range map[int]time.Duration{1: 30 * time.Minute, 2: time.Hour, 3: 2 * time.Hour, 4: 4 * time.Hour, 9: 4 * time.Hour} {
		if got := nextPause(n, 0); got != want {
			t.Errorf("refusal %d: %v", n, got)
		}
	}
	c := tclock.New(time.Unix(0, 0), time.UTC)
	p := PauseRecord{}.Refused(c, 0).Refused(c, 0)
	if p.Refusals != 2 || p.PauseUntilMs != time.Hour.Milliseconds() {
		t.Fatalf("%+v", p)
	}
}

// CR-2: the pause and the attempts are kept across a restart through the store.
func TestPauseKeptAcrossRestart(t *testing.T) {
	m := newMulti(t, nil, nil)
	store := &memPauses{}
	o := m.r.o
	o.Pauses = store
	r, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	m.r.Close()
	m.r = r
	m.ls.set(refusing(0))
	m.personEngine("librespeed")
	r.Close()
	if rec, _ := store.Load("librespeed"); rec.Attempts != 1 || rec.Refusals != 1 || rec.PauseUntilMs == 0 {
		t.Fatalf("stored %+v", rec)
	}
	r2, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	m.r = r2
	m.personEngine("librespeed")
	if len(m.ls.calls()) != 1 {
		t.Fatal("pause lost on restart")
	}
}

// Ookla's hourly rule: MinInterval holds a run a person did not start, never a person's.
func TestMinIntervalHoldsOnlyUnstartedByPerson(t *testing.T) {
	m := newMulti(t, nil, nil)
	mk := m.maker()
	mk.MinInterval = func(speedconf.Settings) time.Duration { return time.Hour }
	m.r.setPause("librespeed", PauseRecord{}.Attempt(m.clk))
	conf := m.conf
	for o, want := range map[budget.Origin]speed.Reason{budget.OriginScheduled: ReasonEngineInterval, budget.OriginPerson: ""} {
		if got := m.r.held(&job{origin: o}, mk, conf); got != want {
			t.Errorf("origin %v: %q", o, got)
		}
	}
	m.clk.Advance(time.Hour)
	if got := m.r.held(&job{origin: budget.OriginScheduled}, mk, conf); got != "" {
		t.Errorf("after the hour: %q", got)
	}
}

// Every start is recorded before the engine runs, refused or not.
func TestAttemptRecordedBeforeStart(t *testing.T) {
	m := newMulti(t, nil, nil)
	var seen uint64
	m.ls.set(func(context.Context, speed.Request) (speed.Result, error) {
		seen = m.r.pauseOf("librespeed").Attempts
		return okResult(), nil
	})
	m.personEngine("librespeed")
	if seen != 1 || m.r.pauseOf("librespeed").Refusals != 0 {
		t.Fatalf("attempts seen during the run %d", seen)
	}
}

// CR-2: the pause runs on boot time: a wall clock set back or forward neither lengthens nor
// shortens it; after a reboot the persisted wall-clock end is the fallback.
func TestPauseOnBootTime(t *testing.T) {
	c := tclock.New(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), time.UTC)
	p := PauseRecord{}.Refused(c, 0) // 30 min
	c.StepWall(time.Hour)
	if !p.PausedAt(c) {
		t.Fatal("a wall step forward ended the pause")
	}
	c.StepWall(-3 * time.Hour)
	c.Advance(31 * time.Minute)
	if p.PausedAt(c) {
		t.Fatal("a wall step back held the pause past its boot-time end")
	}
	q := PauseRecord{}.Refused(c, 0)
	c.NewBoot(time.Minute)
	if !q.PausedAt(c) {
		t.Fatal("reboot: the wall-clock fallback lost the pause")
	}
	c.Advance(31 * time.Minute)
	if q.PausedAt(c) {
		t.Fatal("reboot: still paused after the wall-clock end")
	}
}

// Orchestrator 2026-12-03 (M-06): a scheduled run refused with Retry-After 3600 s (Cloudflare's
// 429; the fake LibreSpeed stands in for any HTTP engine) keeps that engine out of the cycles
// until it expires, with no start; the other engines of the cycle still run; after it the
// engine runs again.
func TestScheduledRetryAfterSkipsEngineOthersRun(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.edit(func(c *speedconf.Settings) {
		c.Speedtest.Iperf3IntervalMin, c.Speedtest.LibreSpeed.IntervalMin = 15, 15
	})
	m.ls.set(refusing(3600 * time.Second))
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	if len(m.ls.calls()) != 1 || len(m.eng.calls()) != 1 {
		t.Fatalf("first cycle: ls %d iperf3 %d rows %s", len(m.ls.calls()), len(m.eng.calls()), engines(m.rows()))
	}
	m.ls.set(nil)
	m.pass(55*time.Minute, time.Minute)
	if len(m.ls.calls()) != 1 {
		t.Fatalf("started inside Retry-After: rows %s", engines(m.rows()))
	}
	if rows := m.rows(); len(rows) < 3 || str(rows[2].ReasonCode) != string(ReasonEnginePaused) {
		t.Fatalf("no engine_paused row: %s", engines(rows))
	}
	if len(m.eng.calls()) < 3 {
		t.Fatalf("the other engine did not run in the next cycles: rows %s", engines(m.rows()))
	}
	m.pass(70*time.Minute, time.Minute)
	if len(m.ls.calls()) < 2 {
		t.Fatalf("not started after Retry-After: rows %s", engines(m.rows()))
	}
	t.Logf("rows %s", engines(m.rows()))
}

// M-06 follow-up: Paused lists the refused engine with the end of its Retry-After on the wall
// clock and the reason server_refused; a wall step does not move the end, a new boot falls back
// to the stored wall-clock end, and the engine leaves the list when the pause is over.
func TestPausedListsRefusedEngine(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.ls.set(refusing(3600 * time.Second))
	if got := m.r.Paused(); got == nil || len(got) != 0 {
		t.Fatalf("paused before any refusal: %#v", got)
	}
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	got := m.r.Paused()
	if len(got) != 1 || got[0].Engine != "librespeed" || got[0].Reason != speed.ReasonServerRefused {
		t.Fatalf("paused %+v", got)
	}
	end := got[0].UntilMs
	now := m.clk.Wall().UnixMilli()
	if end <= now+57*60_000 || end > now+60*60_000 {
		t.Fatalf("end %d is not about an hour after now %d", end, now)
	}
	m.clk.StepWall(2 * time.Hour)
	if g := m.r.Paused(); len(g) != 1 || g[0].UntilMs != end+2*3600_000 {
		t.Fatalf("after a wall step: %+v, want the end two hours later on the new wall clock", g)
	}
	m.clk.StepWall(-2 * time.Hour)
	m.clk.NewBoot(time.Minute)
	if g := m.r.Paused(); len(g) != 1 || g[0].UntilMs != end {
		t.Fatalf("after a reboot: %+v, want the stored end %d", g, end)
	}
	m.clk.Advance(time.Hour)
	if g := m.r.Paused(); len(g) != 0 {
		t.Fatalf("still paused after the end: %+v", g)
	}
}

// HEAL slice 2 (Python anti_ban.clear_quarantine): ClearPause ends a pause at once and the
// engine runs again; refusals in a row restart from 30 min; an engine not of the set is refused;
// the cleared record is saved (a restart keeps it cleared); clearing a free engine lists nothing.
func TestClearPause(t *testing.T) {
	m := newMulti(t, nil, nil)
	store := &memPauses{}
	o := m.r.o
	o.Pauses = store
	r, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	m.r.Close()
	m.r = r
	defer r.Close()
	m.ls.set(refusing(0))
	if _, err := m.r.ClearPause("nope"); err != ErrNotInSet {
		t.Fatalf("unknown engine: %v", err)
	}
	if got, err := m.r.ClearPause(ClearAll); err != nil || len(got) != 0 {
		t.Fatalf("nothing paused: %v %v", got, err)
	}
	m.personEngine("librespeed")
	m.personEngine("librespeed")
	if len(m.ls.calls()) != 1 {
		t.Fatal("not paused")
	}
	got, err := m.r.ClearPause("librespeed")
	if err != nil || len(got) != 1 || got[0] != "librespeed" || len(m.r.Paused()) != 0 {
		t.Fatalf("clear: %v %v paused %v", got, err, m.r.Paused())
	}
	if rec, _ := store.Load("librespeed"); rec.PauseUntilMs != 0 || rec.Refusals != 0 {
		t.Fatalf("stored record not cleared: %+v", rec)
	}
	m.personEngine("librespeed")
	if len(m.ls.calls()) != 2 {
		t.Fatal("not started after clear")
	}
	if p := m.r.Paused(); len(p) != 1 || p[0].LeftMs != 30*60_000 {
		t.Fatalf("after a new refusal: %+v, want 30 min left", p)
	}
}

// LOGFIX: a paused engine's job says not_run engine_paused (the row stays stored as skipped).
func TestPausedSaysNotRun(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.ls.set(refusing(0))
	m.personEngine("librespeed")
	v := m.personEngine("librespeed")
	if len(v.Rows) != 1 || v.Rows[0].Status != statusNotRun || v.Rows[0].ReasonCode != string(ReasonEnginePaused) || !v.Rows[0].Stored {
		t.Fatalf("%+v", v.Rows)
	}
}
