package runner

import (
	"context"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/sched"
	"nmb/internal/speedstore"
	tclock "nmb/internal/testbed/clock"
)

// skipsOf is the count of one hold in a status.
func skipsOf(st Status, h sched.Hold) uint64 { return st.Sched.Skips[holdIndex(h)] }

// M04B-R2, R14 (KF-0284, KF-0242): off by default, manual, no server; none of them starts a
// test, and switching the schedule on takes effect without a restart, within sched.Recheck.
func TestStates(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Iperf.AutomatedEnabled = false })
	f.r.Start()
	f.pass(3*time.Hour, 5*time.Minute)
	if st := f.r.Status(); st.Sched.State != sched.StateOff || st.Sched.NextKnown || st.NextRunTS != 0 || len(f.eng.calls()) != 0 {
		t.Fatalf("off: %+v, %d engine runs", st.Sched, len(f.eng.calls()))
	}
	f.edit(func(c *speedconf.Settings) {
		c.Iperf.AutomatedEnabled, c.Speedtest.ScheduleMode = true, schema.SpeedtestScheduleModeManual
	})
	f.pass(3*time.Hour, 5*time.Minute)
	if st := f.r.Status(); st.Sched.State != sched.StateManual || len(f.eng.calls()) != 0 {
		t.Fatalf("manual: %+v", st.Sched)
	}
	f.edit(func(c *speedconf.Settings) { c.Speedtest.ScheduleMode = schema.SpeedtestScheduleModeScheduled })
	f.pass(5*time.Minute, 5*time.Minute) // the first wait (1 min from the start) is long over: due now
	if st := f.r.Status(); st.Sched.State != sched.StateWaiting || st.Sched.Runs != 1 || len(f.eng.calls()) != 1 || st.Sched.Last != outcomeOK {
		t.Fatalf("switched on: %+v, %d engine runs", st.Sched, len(f.eng.calls()))
	}
	if len(f.rows()) != 1 || f.rows()[0].Trigger != "schedule" {
		t.Errorf("rows %+v", f.rows())
	}
}

// M04B-R1 (KF-0221): a refused value of a schedule key stops the schedule with the reason and
// the key; it never runs on the default; a corrected file starts it again.
func TestConfigRefusal(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) {
		c.Issues = []speedconf.Issue{{Section: "speedtest", Key: "schedule_quiet", Line: 7, Code: "type"}}
	})
	f.r.Start()
	f.pass(3*time.Hour, 5*time.Minute)
	st := f.r.Status()
	if st.Sched.State != sched.StateRefused || st.Sched.Reason != sched.ReasonConfigInvalid || st.Sched.Key != "speedtest.schedule_quiet" ||
		st.Sched.NextKnown || len(f.eng.calls()) != 0 || len(f.rows()) != 0 {
		t.Fatalf("refused: %+v, %d engine runs", st.Sched, len(f.eng.calls()))
	}
	f.edit(func(c *speedconf.Settings) { c.Issues = nil })
	f.pass(5*time.Minute, 5*time.Minute)
	if st := f.r.Status(); st.Sched.State != sched.StateWaiting || st.Sched.Reason != "" || st.Sched.Key != "" || len(f.eng.calls()) != 1 {
		t.Fatalf("corrected: %+v", st.Sched)
	}
}

// M04B-R5, R16, R3 (KF-0159): no scheduled test while the line is not up: nothing reaches the
// engine, the start is tried again every 5 min, the skip is counted and is one skipped row per
// reason and hour, and it is not a result (the status's last result stays absent).
func TestLineGate(t *testing.T) {
	for line, hold := range map[string]sched.Hold{"down": sched.HoldLineDown, "losing": sched.HoldLineLosing,
		"unknown": sched.HoldLineUnknown, "": sched.HoldLineUnknown} {
		f := newFixture(t)
		f.setLine(line)
		f.r.Start()
		f.pass(time.Minute, time.Minute) // due: held
		st := f.r.Status()
		if skipsOf(st, hold) != 1 || st.Sched.Last != schedHeld || st.Sched.LastReason != string(hold) || st.Sched.NextIn != 0 || st.Last {
			t.Fatalf("%q: %+v", line, st)
		}
		f.pass(64*time.Minute, time.Minute) // tries every 5 min: 13 by 61 min
		st = f.r.Status()
		if got := skipsOf(st, hold); got != 13 || len(f.eng.calls()) != 0 || st.Sched.Runs != 0 {
			t.Fatalf("%q: %d skips, %d engine runs", line, got, len(f.eng.calls()))
		}
		rows := f.rows()
		if len(rows) != 2 { // at 1 min and at 61 min
			t.Fatalf("%q: %d rows in 65 min", line, len(rows))
		}
		for _, r := range rows {
			if r.Status != statusSkipped || str(r.ReasonCode) != string(hold) || r.Trigger != "schedule" || r.DownBps != nil ||
				r.BytesDown != nil || r.DurationMs != nil || r.ServerHost != nil {
				t.Errorf("%q: row %+v", line, r)
			}
		}
		f.setLine("up")
		f.pass(5*time.Minute, time.Minute)
		if st := f.r.Status(); len(f.eng.calls()) != 1 || st.Sched.Runs != 1 || st.Sched.Last != outcomeOK || st.Sched.NextIn > time.Hour ||
			st.Sched.NextIn < 55*time.Minute {
			t.Fatalf("%q: the line came back: %+v, %d engine runs", line, st.Sched, len(f.eng.calls()))
		}
	}
}

// M04B-R5, D11: the line is looked at again before each server of a scheduled job; the rest of
// the job does not run and writes no row. A person's job is not held by the line.
func TestLineGateInsideJob(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Iperf.ExtraServers = []string{"192.0.2.11:5201", "192.0.2.12:5201"} })
	f.eng.set(func(context.Context, speed.Request) speed.Result {
		f.setLine("down") // the line goes down during the first server's test
		return okResult()
	})
	f.r.Start()
	f.pass(time.Minute, time.Minute)
	if n := len(f.eng.calls()); n != 1 || len(f.rows()) != 1 {
		t.Fatalf("%d engine runs, %d rows", n, len(f.rows()))
	}
	v, _ := f.r.jobOf(1)
	if len(v.Rows) != 2 || v.Rows[1].Status != statusNotRun || v.Rows[1].ReasonCode != string(sched.HoldLineDown) {
		t.Errorf("job %+v", v)
	}
	if p := f.person(); len(p.Rows) != 3 || p.Outcome != outcomeOK {
		t.Errorf("a person's job with the line down: %+v", p)
	}
}

// M04B-R6 (KF-0175, KF-0387; M04A-R5): a due start that finds a person's test running is skipped
// as busy (one row), never queued; the engine never sees two runs.
func TestBusySkips(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Speedtest.Iperf3IntervalMin = 1 })
	started, release := block(f)
	f.r.Start()
	id, queued, err := f.r.Submit()
	if err != nil || queued {
		t.Fatalf("Submit %v %v", queued, err)
	}
	<-started
	if err := f.clk.BlockUntilPending(3, 0); err != nil { // the schedule, the deadline and the sampler
		t.Fatal(err)
	}
	f.clk.Advance(time.Minute) // one interval after the person's engine run began: due, and busy
	eventually(t, "the busy row", func() bool { return len(f.rows()) == 1 })
	r := f.rows()[0]
	if r.Status != statusSkipped || str(r.ReasonCode) != "busy" || r.Trigger != "schedule" || r.DownBps != nil || r.BytesDown != nil {
		t.Errorf("busy row %+v", r)
	}
	if st := f.r.Status(); skipsOf(st, sched.HoldBusy) != 1 || !st.Running || st.JobID != id || st.Waiting != 0 {
		t.Errorf("status %+v", st)
	}
	close(release)
	f.waitJob(id)
	if len(f.eng.calls()) != 1 {
		t.Errorf("%d engine runs", len(f.eng.calls()))
	}
}

// M04B-R7, R8 (KF-0294): a metered link carries no scheduled test until the owner decided for
// its class; with a cap the engine gets a byte budget, never Unlimited.
func TestMeteredNeedsDecision(t *testing.T) {
	f := newFixture(t)
	f.links.metered = true
	f.r.Start()
	f.pass(time.Minute, time.Minute)
	if rows := f.rows(); len(f.eng.calls()) != 0 || len(rows) != 1 || str(rows[0].ReasonCode) != "metered_undecided" || rows[0].Status != statusSkipped {
		t.Fatalf("undecided: %d engine runs, rows %+v", len(f.eng.calls()), rows)
	}
	if st := f.r.Status(); st.Sched.Last != outcomeSkipped || st.Sched.LastReason != "metered_undecided" || st.Sched.Runs != 1 {
		t.Errorf("status %+v", st.Sched)
	}
	f.edit(capConf(100))
	f.pass(time.Hour, 5*time.Minute)
	calls := f.eng.calls()
	if len(calls) != 1 || calls[0].Budget.Unlimited || !calls[0].Budget.Decided || calls[0].Budget.MaxBytes == 0 || calls[0].Budget.MaxBytes >= 100_000_000 {
		t.Fatalf("with a cap of 100 MB: %+v", calls)
	}
}

// quietFixture: a window 10:30-11:30, the first start due at 10:45 (the clock starts at 10:00).
func quietFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixtureWith(t, 45*time.Minute, nil)
	f.edit(func(c *speedconf.Settings) {
		c.Speedtest.ScheduleQuiet = speedconf.Window{Set: true, Start: 630, End: 690}
	})
	return f
}

// M04B-R9, R16: no scheduled test starts inside the quiet window; it is no row; the first try
// after the window's end starts the test.
func TestQuietWindow(t *testing.T) {
	f := quietFixture(t)
	f.r.Start()
	f.pass(85*time.Minute, 5*time.Minute) // to 11:25: tries at 10:45, 10:50 .. 11:25
	st := f.r.Status()
	if skipsOf(st, sched.HoldQuietWindow) != 9 || len(f.eng.calls()) != 0 || len(f.rows()) != 0 || st.Sched.LastReason != "quiet_window" {
		t.Fatalf("in the window: %+v, rows %d", st.Sched, len(f.rows()))
	}
	f.pass(5*time.Minute, 5*time.Minute) // 11:30: the end is outside
	if st := f.r.Status(); len(f.eng.calls()) != 1 || st.Sched.Runs != 1 || skipsOf(st, sched.HoldQuietWindow) != 9 {
		t.Fatalf("after the window: %+v", st.Sched)
	}
}

// M04B-R9, R10: the window is judged by the wall clock of each try: a step out of the window
// lets the next try start (one test, no burst), a step into it holds the next.
func TestQuietWindowAndWallSteps(t *testing.T) {
	f := quietFixture(t)
	f.r.Start()
	f.pass(50*time.Minute, 5*time.Minute) // 10:50, held twice
	f.clk.StepWall(2 * time.Hour)         // 12:50
	f.pass(5*time.Minute, 5*time.Minute)
	if len(f.eng.calls()) != 1 {
		t.Fatalf("%d engine runs after the step out of the window", len(f.eng.calls()))
	}
	f.clk.StepWall(-3 * time.Hour) // 09:55; the next is due an hour after the run, at 10:55
	f.pass(2*time.Hour, 5*time.Minute)
	st := f.r.Status()
	if len(f.eng.calls()) != 2 || st.Sched.Runs != 2 { // held from 10:55 to 11:25, run at 11:30, next due 12:30
		t.Fatalf("%d engine runs: %+v", len(f.eng.calls()), st.Sched)
	}
	if got := skipsOf(st, sched.HoldQuietWindow); got != 2+7 {
		t.Errorf("%d holds", got)
	}
}

// M04B-R9, D5: a window with a clock that is not synced: no scheduled test (fail closed), no
// row, and no wall time is shown; without a window the unsynced clock holds nothing.
func TestQuietWindowNeedsSyncedClock(t *testing.T) {
	f := quietFixture(t)
	f.setSync(false)
	f.clk.StepWall(-56 * 365 * 24 * time.Hour) // a router without RTC: far outside the window by its clock
	f.r.Start()
	f.pass(2*time.Hour, 5*time.Minute)
	st := f.r.Status()
	if skipsOf(st, sched.HoldClockUnsync) != 16 || len(f.eng.calls()) != 0 || len(f.rows()) != 0 || st.NextRunTS != 0 || st.LastRunTS != 0 || !st.Sched.NextKnown {
		t.Fatalf("unsynced with a window: %+v", st)
	}
	f.setSync(true)
	f.clk.StepWall(56*365*24*time.Hour + 0) // the clock is set: 12:00
	f.pass(5*time.Minute, 5*time.Minute)
	if len(f.eng.calls()) != 1 {
		t.Fatalf("%d engine runs once synced", len(f.eng.calls()))
	}
	g := newFixture(t)
	g.setSync(false)
	g.r.Start()
	g.pass(time.Minute, time.Minute)
	if st := g.r.Status(); len(g.eng.calls()) != 1 || st.NextRunTS != 0 || st.LastRunTS != 0 || st.Sched.NextIn != time.Hour {
		t.Fatalf("unsynced without a window: %+v", st)
	}
}

// M04B-R3, R10 (KF-0052, KF-0253): wall-clock steps (this PC's +12 s and back, hours, a jump to
// 1970 and back) move no due time, start no test and lose none: one job per interval, on the
// monotonic minute it was due.
func TestWallStepsMoveNothing(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Speedtest.Iperf3IntervalMin = 30 })
	f.r.Start()
	steps := []time.Duration{12 * time.Second, -12 * time.Second, 3 * time.Hour, -26 * time.Hour, -56 * 365 * 24 * time.Hour,
		56*365*24*time.Hour + 23*time.Hour, -time.Minute, 30 * time.Minute}
	for minute := 1; minute <= 181; minute++ {
		f.clk.StepWall(steps[minute%len(steps)])
		f.pass(time.Minute, time.Minute)
		if want := 1 + (minute-1)/30; len(f.eng.calls()) != want {
			t.Fatalf("minute %d: %d engine runs, want %d", minute, len(f.eng.calls()), want)
		}
		if st := f.r.Status(); st.Sched.NextIn != time.Duration(30-(minute-1)%30)*time.Minute {
			t.Fatalf("minute %d: next in %v", minute, st.Sched.NextIn)
		}
	}
}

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

// M04B-R12 (scheduler.py's engine interval counts from any run of the engine): a person's run
// that reached the engine moves the next scheduled start one interval after it; one that did
// not (a metered link without a decision) moves nothing.
func TestPersonRunMovesSchedule(t *testing.T) {
	f := newFixture(t)
	f.r.Start()
	f.pass(40*time.Second, 40*time.Second)
	f.person()
	f.idle()
	f.pass(5*time.Minute, time.Minute)
	if st := f.r.Status(); len(f.eng.calls()) != 1 || st.Sched.Runs != 0 || st.Sched.NextIn != 55*time.Minute { // due at 0:40 + 60 min
		t.Fatalf("after a person's run: %+v, %d engine runs", st.Sched, len(f.eng.calls()))
	}
	g := newFixture(t)
	g.links.metered = true
	g.r.Start()
	g.pass(40*time.Second, 40*time.Second)
	if v := g.person(); v.Rows[0].ReasonCode != "metered_undecided" {
		t.Fatalf("job %+v", v)
	}
	g.idle()
	if st := g.r.Status(); st.Sched.NextIn != 20*time.Second {
		t.Errorf("a person's run that never reached the engine moved the schedule: %v", st.Sched.NextIn)
	}
}

// M04B-R4: with jitter the due time is the interval plus sched.Jitter of the boot id and the
// counter: never earlier than the interval, never later than the interval and its share.
func TestJitterSpreadsStarts(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Speedtest.ScheduleJitterPct = 10 })
	f.r.Start()
	boot, _ := f.clk.Boot()
	differ := false
	for n := uint64(1); n <= 6; n++ {
		f.pass(f.r.Status().Sched.NextIn, 5*time.Minute)
		if got := uint64(len(f.eng.calls())); got != n {
			t.Fatalf("%d engine runs, want %d", got, n)
		}
		want := time.Hour + sched.Jitter(boot.Boot, n, time.Hour, 10)
		if got := f.r.Status().Sched.NextIn; got != want || got < time.Hour || got > 66*time.Minute {
			t.Fatalf("wait %d: %v, want %v", n, got, want)
		}
		differ = differ || want != time.Hour+sched.Jitter(boot.Boot, 1, time.Hour, 10)
	}
	if !differ {
		t.Error("six waits with the same jitter")
	}
}

// M04B-R15 (KF-0234): a second Start does nothing: one schedule, one job per interval.
func TestOneSchedule(t *testing.T) {
	f := newFixture(t)
	f.r.Start()
	f.r.Start()
	f.r.Start()
	f.pass(time.Minute, time.Minute)
	f.pass(2*time.Hour, 5*time.Minute)
	if n := len(f.eng.calls()); n != 3 || f.clk.Pending() != 1 {
		t.Errorf("%d engine runs in 2 h 1 min, %d timers", n, f.clk.Pending())
	}
}

// countingLinks counts the reads of the link facts.
type countingLinks struct {
	*fakeLinks
	n *int
}

func (c countingLinks) Route(f int) (string, error) { *c.n++; return c.fakeLinks.Route(f) }

// M04B-R13 (KF-0243): reading the status reads no settings, no line state, no clock-sync state
// and no link: it is the schedule's state as its last evaluation left it.
func TestStatusMeasuresNothing(t *testing.T) {
	f := newFixture(t)
	var settings, line, synced, routes int
	r, err := New(Options{Clock: f.clk, Engine: f.eng, Store: f.store, Links: countingLinks{f.links, &routes}, Dial: f.r.o.Dial,
		Settings: func() speedconf.Settings { settings++; return f.settings() },
		Line:     func() string { line++; return "up" },
		Synced:   func() (bool, bool) { synced++; return true, true }})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, ok := r.begin(); !ok {
		t.Fatal("begin")
	}
	before := [4]int{settings, line, synced, routes}
	for range 100 {
		if st := r.Status(); st.Sched.State != sched.StateWaiting || st.Sched.NextIn != time.Hour {
			t.Fatalf("status %+v", st.Sched)
		}
	}
	if after := [4]int{settings, line, synced, routes}; after != before {
		t.Errorf("100 status reads asked the sources: %v -> %v", before, after)
	}
}

// M04B-R13: the schedule's members: next in from the monotonic clock, the last outcome and its
// age, the counters; before Start and after Close nothing is claimed.
func TestStatusMembers(t *testing.T) {
	f := newFixture(t)
	if st := f.r.Status(); st.Sched != (SchedStatus{}) || st.NextRunTS != 0 {
		t.Fatalf("before Start: %+v", st)
	}
	f.setLine("down")
	f.r.Start()
	f.pass(time.Minute, time.Minute)
	f.setLine("up")
	f.pass(3*time.Minute, time.Minute)
	if st := f.r.Status(); st.Sched.Last != schedHeld || st.Sched.LastAge != 3*time.Minute || st.Sched.NextIn != 0 {
		t.Fatalf("held: %+v", st.Sched)
	}
	f.pass(2*time.Minute, time.Minute)
	f.pass(7*time.Minute, time.Minute)
	st := f.r.Status()
	want := SchedStatus{State: sched.StateWaiting, NextIn: 53 * time.Minute, NextKnown: true, Last: outcomeOK, LastAge: 7 * time.Minute, Runs: 1}
	want.Skips[holdIndex(sched.HoldLineDown)] = 1
	if st.Sched != want || st.NextRunTS != testStart().Add(66*time.Minute).UnixMilli() || st.LastRunTS != testStart().Add(6*time.Minute).UnixMilli() {
		t.Fatalf("after the job: %+v, want %+v", st, want)
	}
	f.r.Close()
	if st := f.r.Status(); st.Sched != (SchedStatus{}) || st.NextRunTS != 0 {
		t.Fatalf("after Close: %+v", st)
	}
}

// M04B-R3: a job that runs past its next due time drops that start; the next is on the grid of
// whole intervals from its own start, not at once.
func TestLongJobDropsItsNextStart(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Speedtest.Iperf3IntervalMin = 1 })
	f.eng.set(func(context.Context, speed.Request) speed.Result {
		f.clk.Advance(150 * time.Second) // the test takes two and a half intervals
		return okResult()
	})
	f.r.Start()
	f.pass(time.Minute, time.Minute)
	if st := f.r.Status(); len(f.eng.calls()) != 1 || st.Sched.NextIn != 30*time.Second {
		t.Fatalf("after the long job: %d engine runs, next in %v", len(f.eng.calls()), st.Sched.NextIn)
	}
}
