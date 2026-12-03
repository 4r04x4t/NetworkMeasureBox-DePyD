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
	p := PauseRecord{}.Refused(time.Unix(0, 0), 0).Refused(time.Unix(0, 0), 0)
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
	m.r.setPause("librespeed", PauseRecord{}.Attempt(m.clk.Wall()))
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
