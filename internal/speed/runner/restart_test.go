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

// crashLoopTests is the tests run by a crash loop: twenty starts at clk, each ended after
// 59 min; the stick holds a row of long ago.
func crashLoopTests(t *testing.T, clk *tclock.FakeClock) int {
	t.Helper()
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
	return len(f.eng.calls())
}

// M04B-R11, D6, D8: the first due time is one full interval after the start: with no row, with
// a row but a start later than 10 min after the boot, with an unsynced clock, with a row in the
// future. A crash loop therefore starts no test at all.
func TestRestartWaitsFullInterval(t *testing.T) {
	fresh := func() *tclock.FakeClock { return tclock.New(testStart(), time.UTC, tclock.WithUptime(2*time.Minute)) }
	late := func() *tclock.FakeClock { return tclock.New(testStart(), time.UTC, tclock.WithUptime(11*time.Minute)) }
	for name, f := range map[string]*fixture{
		"no row, fresh boot":        restartFixture(t, fresh(), 0),
		"row in the future":         restartFixture(t, fresh(), -time.Minute),
		"old row, clock not synced": func() *fixture { f := restartFixture(t, fresh(), 5*time.Hour); f.setSync(false); return f }(),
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
	if restartAge {
		return // the general build's rule: TestRestartCountsFromTheLastRun
	}
	for name, f := range map[string]*fixture{
		"old row, late start":        restartFixture(t, late(), 5*time.Hour),
		"boot not known":             restartFixture(t, tclock.New(testStart(), time.UTC, tclock.WithBootUnknown()), 5*time.Hour),
		"default uptime of the fake": restartFixture(t, nil, 5*time.Hour),
	} {
		f.r.Start()
		if st := f.r.Status(); st.Sched.NextIn != time.Hour {
			t.Errorf("%s: next in %v", name, st.Sched.NextIn)
		}
	}
	if n := crashLoopTests(t, late()); n != 0 {
		t.Errorf("a crash loop started %d tests", n)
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

// Round 2, F7: a router without RTC is not synced when nmbd starts. When the clock becomes
// synced while the boot is younger than 10 min and no job has started, the stick's row is looked
// at once, at that evaluation: the wait from that moment is what is left of the interval, at
// least 10 min. Later than 10 min after the boot, or without a row, the full interval stays.
func TestRestartRowSeenWhenTheClockSyncsLater(t *testing.T) {
	start := func(uptime, rowAge time.Duration) *fixture {
		f := restartFixture(t, tclock.New(testStart(), time.UTC, tclock.WithUptime(uptime)), rowAge)
		f.setSync(false)
		f.r.Start()
		if st := f.r.Status(); st.Sched.NextIn != time.Hour {
			t.Fatalf("unsynced at the start: next in %v", st.Sched.NextIn)
		}
		f.pass(3*time.Minute, time.Minute)
		f.setSync(true)                    // the clock is set 3 min after the start
		f.pass(2*time.Minute, time.Minute) // the evaluation 5 min after the start sees it
		return f
	}
	for name, c := range map[string]struct {
		uptime, rowAge, want time.Duration
	}{
		"row 50 min old at the start: the floor of 10 min from the moment": {time.Minute, 50 * time.Minute, 10 * time.Minute},
		"row 20 min old: 35 min are left at the moment":                    {time.Minute, 20 * time.Minute, 35 * time.Minute},
		"row 3 days old: 10 min from the moment":                           {4 * time.Minute, 72 * time.Hour, 10 * time.Minute},
		"no row: the full interval":                                        {time.Minute, 0, 55 * time.Minute},
	} {
		f := start(c.uptime, c.rowAge)
		if st := f.r.Status(); st.Sched.NextIn != c.want {
			t.Errorf("%s: next in %v, want %v", name, st.Sched.NextIn, c.want)
		}
		f.pass(c.want-time.Second, 5*time.Minute)
		if len(f.eng.calls()) != 0 {
			t.Errorf("%s: a test before its time", name)
		}
		f.pass(time.Second, time.Second)
		if len(f.eng.calls()) != 1 {
			t.Errorf("%s: no test at its time", name)
		}
	}
	// it is looked at once: a row that appears after that moment changes nothing
	f := start(time.Minute, 0)
	if _, err := f.store.Append(speedstore.Row{TS: f.clk.Wall().Add(-50 * time.Minute).UnixMilli(), Trigger: "manual", Status: "ok", Engine: "iperf3"}); err != nil {
		t.Fatal(err)
	}
	f.pass(5*time.Minute, 5*time.Minute)
	if st := f.r.Status(); st.Sched.NextIn != 50*time.Minute {
		t.Errorf("a later row moved the first wait: %v", st.Sched.NextIn)
	}
}

// SCHEDFIX: on the general build a restart long after the boot (an install, an update) counts
// the first wait from the store's newest run: an overdue schedule runs 10 min after the start,
// a recent run leaves what is left of the interval, no run waits the full interval. On the
// router the full interval stays (TestRestartWaitsFullInterval).
func TestRestartCountsFromTheLastRun(t *testing.T) {
	late := func() *tclock.FakeClock { return tclock.New(testStart(), time.UTC, tclock.WithUptime(5*time.Hour)) }
	want := map[time.Duration]time.Duration{5 * time.Hour: 10 * time.Minute, 20 * time.Minute: 40 * time.Minute, 0: time.Hour}
	if !restartAge {
		want = map[time.Duration]time.Duration{5 * time.Hour: time.Hour, 20 * time.Minute: time.Hour, 0: time.Hour}
	}
	for age, w := range want {
		f := restartFixture(t, late(), age)
		f.r.Start()
		if st := f.r.Status(); st.Sched.NextIn != w || !st.Sched.NextKnown {
			t.Errorf("row %v old: next in %v, want %v", age, st.Sched.NextIn, w)
		}
		f.pass(w-time.Second, 5*time.Minute)
		if len(f.eng.calls()) != 0 {
			t.Errorf("row %v old: a test before %v", age, w)
		}
		f.pass(time.Second, time.Second)
		if len(f.eng.calls()) != 1 {
			t.Errorf("row %v old: no test at %v", age, w)
		}
	}
	// the clock syncs 3 min after a late start: the row is seen then, 10 min from that moment
	f := restartFixture(t, late(), 5*time.Hour)
	f.setSync(false)
	f.r.Start()
	f.pass(3*time.Minute, time.Minute)
	f.setSync(true)
	f.pass(2*time.Minute, time.Minute)
	w := 55 * time.Minute
	if restartAge {
		w = 10 * time.Minute
	}
	if st := f.r.Status(); st.Sched.NextIn != w {
		t.Errorf("synced later: next in %v, want %v", st.Sched.NextIn, w)
	}
}
