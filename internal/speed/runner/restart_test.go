package runner

import (
	"testing"
	"time"

	"nmb/internal/speedstore"
	tclock "nmb/internal/testbed/clock"
)

// restartFixture: a runner on clk with the rule of R11 (no first-wait override) over a store that
// already holds a measured row at rowAge before now (0: no row).
func restartFixture(t *testing.T, clk *tclock.FakeClock, rowAge time.Duration) *fixture {
	t.Helper()
	f := newFixtureWith(t, 0, clk)
	if rowAge != 0 {
		ts := f.clk.Wall().Add(-rowAge).UnixMilli()
		if _, err := f.store.Append(speedstore.Row{TS: ts, Trigger: "schedule", Status: "ok", Engine: "iperf3"}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// M04B-R11, D6, D8: the first due time is one full interval after the start: with no row, with
// a row but a start later than 10 min after the boot, with an unsynced clock, with a row in the
// future. A crash loop therefore starts no test at all.
func TestRestartWaitsFullInterval(t *testing.T) {
	fresh := func() *tclock.FakeClock { return tclock.New(testStart(), time.UTC, tclock.WithUptime(2*time.Minute)) }
	late := func() *tclock.FakeClock { return tclock.New(testStart(), time.UTC, tclock.WithUptime(11*time.Minute)) }
	for name, f := range map[string]*fixture{
		"no row, fresh boot":         restartFixture(t, fresh(), 0),
		"old row, late start":        restartFixture(t, late(), 5*time.Hour),
		"row in the future":          restartFixture(t, fresh(), -time.Minute),
		"boot not known":             restartFixture(t, tclock.New(testStart(), time.UTC, tclock.WithBootUnknown()), 5*time.Hour),
		"old row, clock not synced":  func() *fixture { f := restartFixture(t, fresh(), 5*time.Hour); f.setSync(false); return f }(),
		"default uptime of the fake": restartFixture(t, nil, 5*time.Hour),
	} {
		f.r.Start()
		if st := f.r.Status(); st.Sched.NextIn != time.Hour || !st.Sched.NextKnown {
			t.Errorf("%s: next in %v", name, st.Sched.NextIn)
		}
		f.pass(time.Hour-time.Second, 5*time.Minute)
		if len(f.eng.calls()) != 0 {
			t.Errorf("%s: a test before the full interval", name)
		}
		f.pass(time.Second, time.Second)
		if len(f.eng.calls()) != 1 {
			t.Errorf("%s: no test at the full interval", name)
		}
	}
	// a crash loop: twenty starts, each ended after 59 min; the stick holds a row of long ago
	clk := late()
	var f *fixture
	for range 20 {
		if f != nil {
			f.r.Close()
		}
		g := restartFixture(t, clk, 0)
		if f != nil {
			g.eng, g.store = f.eng, f.store
		} else if _, err := g.store.Append(speedstore.Row{TS: 1, Trigger: "schedule", Status: "ok", Engine: "iperf3"}); err != nil {
			t.Fatal(err)
		}
		f = g
		f.r.Start()
		f.pass(59*time.Minute, 5*time.Minute)
	}
	if len(f.eng.calls()) != 0 {
		t.Errorf("a crash loop started %d tests", len(f.eng.calls()))
	}
}

// M04B-R11: on a start within 10 min of the boot, with a synced clock, the store's newest
// measured row shortens the first wait to what is left of the interval, at least 10 min.
func TestRestartUsesStickRow(t *testing.T) {
	for age, want := range map[time.Duration]time.Duration{50 * time.Minute: 10 * time.Minute, 20 * time.Minute: 40 * time.Minute,
		59 * time.Minute: 10 * time.Minute, 26 * time.Hour: 10 * time.Minute, time.Second: time.Hour - time.Second} {
		f := restartFixture(t, tclock.New(testStart(), time.UTC, tclock.WithUptime(9*time.Minute)), age)
		f.r.Start()
		if st := f.r.Status(); st.Sched.NextIn != want {
			t.Errorf("row %v old: next in %v, want %v", age, st.Sched.NextIn, want)
		}
		f.pass(want-time.Second, 5*time.Minute)
		if len(f.eng.calls()) != 0 {
			t.Errorf("row %v old: a test before %v", age, want)
		}
		f.pass(time.Second, time.Second)
		if len(f.eng.calls()) != 1 {
			t.Errorf("row %v old: no test at %v", age, want)
		}
	}
	// a skipped row is no run
	f := newFixtureWith(t, 0, tclock.New(testStart(), time.UTC, tclock.WithUptime(time.Minute)))
	reason := "line_down"
	if _, err := f.store.Append(speedstore.Row{TS: testStart().Add(-50 * time.Minute).UnixMilli(), Trigger: "schedule",
		Status: statusSkipped, Engine: "iperf3", ReasonCode: &reason}); err != nil {
		t.Fatal(err)
	}
	f.r.Start()
	if st := f.r.Status(); st.Sched.NextIn != time.Hour {
		t.Errorf("a skipped row shortened the wait: %v", st.Sched.NextIn)
	}
}
