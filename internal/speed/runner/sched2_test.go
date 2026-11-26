package runner

import (
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/sched"
	tclock "nmb/internal/testbed/clock"
)

// The schedule's tests of round 2 (the independent check of 43d15dd) and of the fix of 9c18dd7.

// Round 2, F3: the line is up at the decision and down before the job's first server: the job
// reached no engine, so it is a hold: counted as line_down, not as a run, the base not moved,
// tried again after the retry time, and then the test runs.
func TestJobWithoutEngineIsAHold(t *testing.T) {
	f := newFixture(t)
	f.r.Start()
	f.idle()
	f.mu.Lock()
	f.lineSeq = []string{"up", "down"} // the evaluation's asking, then the job's
	f.mu.Unlock()
	f.pass(time.Minute, time.Minute)
	st := f.r.Status()
	if len(f.eng.calls()) != 0 || st.Sched.Runs != 0 || skipsOf(st, sched.HoldLineDown) != 1 || st.Sched.Last != schedHeld ||
		st.Sched.LastReason != "line_down" || st.Sched.NextIn != sched.Recheck || st.LastRunTS != 0 {
		t.Fatalf("the job without an engine run: %+v, %d engine runs", st, len(f.eng.calls()))
	}
	if v, ok := f.r.jobOf(1); !ok || len(v.Rows) != 1 || v.Rows[0].Status != statusNotRun {
		t.Errorf("job %+v", v)
	}
	heldRows(t, f.rows(), sched.HoldLineDown, 1)
	f.pass(sched.Recheck-time.Second, time.Minute)
	if len(f.eng.calls()) != 0 {
		t.Fatal("tried again before the retry time")
	}
	f.pass(time.Second, time.Second)
	if st := f.r.Status(); len(f.eng.calls()) != 1 || st.Sched.Runs != 1 || st.Sched.NextIn != time.Hour {
		t.Fatalf("the next try: %+v, %d engine runs", st.Sched, len(f.eng.calls()))
	}
}

// Round 2: a settings file that reads differently from the read before it starts no test at that
// evaluation (it may be half-written: a file cut at a line end is a valid shorter file); it is
// read again 10 s later, and the test starts when two reads in a row agree.
func TestSettingsMustReadTheSameTwice(t *testing.T) {
	f := newFixture(t)
	f.r.Start()
	f.pass(59*time.Second, 59*time.Second)
	f.edit(func(c *speedconf.Settings) { c.Sum = 7 }) // the file changed just before the due time
	f.pass(time.Second, time.Second)
	if st := f.r.Status(); len(f.eng.calls()) != 0 || st.Sched.Runs != 0 || st.Sched.Last != "" {
		t.Fatalf("a test on settings read once: %+v", st.Sched)
	}
	f.pass(settle-time.Second, time.Second)
	f.edit(func(c *speedconf.Settings) { c.Sum = 8 }) // and again: still being written
	f.pass(time.Second, time.Second)
	if len(f.eng.calls()) != 0 {
		t.Fatal("a test on settings that changed again")
	}
	f.pass(settle, time.Second)
	if len(f.eng.calls()) != 1 {
		t.Fatalf("%d engine runs once the file read the same twice", len(f.eng.calls()))
	}
}

// Round 2, F6: the quiet window is judged in the box's zone, not in UTC: at 10:10 UTC it is 15:10
// in a zone five hours ahead, inside 14:30-15:30.
func TestQuietWindowInTheBoxZone(t *testing.T) {
	zone := time.FixedZone("Test/Plus5", 5*3600)
	clk := tclock.New(testStart(), zone, tclock.WithZoneDB(tclock.FixtureZoneDB()))
	if loc, ok := clk.Location(); !ok || loc == nil || clk.Wall().In(loc).Hour() != 15 {
		t.Fatalf("the fixture's zone: %v %v", loc, ok)
	}
	f := newFixtureWith(t, 10*time.Minute, clk)
	f.edit(func(c *speedconf.Settings) {
		c.Speedtest.ScheduleQuiet = speedconf.Window{Set: true, Start: 14*60 + 30, End: 15*60 + 30}
	})
	f.r.Start()
	f.pass(10*time.Minute, 5*time.Minute)
	if st := f.r.Status(); skipsOf(st, sched.HoldQuietWindow) != 1 || len(f.eng.calls()) != 0 {
		t.Fatalf("15:10 local, inside the window: %+v, %d engine runs", st.Sched, len(f.eng.calls()))
	}
	f.pass(20*time.Minute, 5*time.Minute) // 15:30 local
	if len(f.eng.calls()) != 1 {
		t.Fatalf("%d engine runs at the window's end", len(f.eng.calls()))
	}
	g := newFixtureWith(t, 10*time.Minute, tclock.New(testStart(), zone, tclock.WithZoneDB(tclock.FixtureZoneDB())))
	g.edit(func(c *speedconf.Settings) {
		c.Speedtest.ScheduleQuiet = speedconf.Window{Set: true, Start: 9*60 + 30, End: 10*60 + 30}
	})
	g.r.Start()
	g.pass(10*time.Minute, 5*time.Minute)
	if len(g.eng.calls()) != 1 {
		t.Fatal("a window that holds 10:10 UTC held a test at 15:10 local")
	}
}

// Round 2, F6 and F8: a wall time taken while the clock was not synced is never shown, also not
// after the clock is synced: the last scheduled job's start and the last result's time.
func TestNoWallTimeFromAnUnsyncedClock(t *testing.T) {
	f := newFixture(t)
	f.setSync(false)
	f.r.Start()
	f.pass(time.Minute, time.Minute) // the job starts and ends with the clock not synced
	if st := f.r.Status(); st.Sched.Runs != 1 || st.LastRunTS != 0 || st.LastTS != 0 || !st.Last || st.NextRunTS != 0 {
		t.Fatalf("unsynced: %+v", st)
	}
	f.setSync(true)
	f.pass(5*time.Minute, 5*time.Minute) // the next evaluation sees the clock synced
	st := f.r.Status()
	if st.LastRunTS != 0 || st.LastTS != 0 {
		t.Fatalf("times of the unsynced clock shown after the sync: run %d, result %d", st.LastRunTS, st.LastTS)
	}
	if st.NextRunTS != testStart().Add(61*time.Minute).UnixMilli() {
		t.Errorf("the next start is shown once synced: %d", st.NextRunTS)
	}
}

// M04B-R13: between the end of a job and the evaluation that follows it the status already has
// the due time: "waiting" is never shown without it (found by routerd's record test: a record
// built in that moment had the state and no speed_sched_next_in_s).
func TestStatusAfterJobHasDueTime(t *testing.T) {
	f := newFixture(t)
	wait, ok := f.r.begin() // the schedule without its goroutine: the test is its loop
	if !ok || wait != time.Minute {
		t.Fatalf("begin: %v %v", wait, ok)
	}
	f.clk.Advance(wait)
	if again := f.r.evaluate(); again != 0 || len(f.eng.calls()) != 1 {
		t.Fatalf("the due evaluation: wait %v, %d engine runs", again, len(f.eng.calls()))
	}
	if st := f.r.Status(); st.Sched.State != sched.StateWaiting || !st.Sched.NextKnown || st.Sched.NextIn != time.Hour {
		t.Fatalf("right after the job: %+v", st.Sched)
	}
	if next := f.r.evaluate(); next != sched.Recheck {
		t.Fatalf("the evaluation after the job sleeps %v", next)
	}
}
