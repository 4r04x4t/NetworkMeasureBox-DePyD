package runner

import (
	"context"
	"errors"
	"math/rand"
	"net"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/sched"
	"nmb/internal/speedstore"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/tier"
)

// The property test of the schedule (brief M-04b section 5): random sequences of time, line
// changes, person's runs, wall-clock steps, sync changes, quiet windows and restarts (with and
// without a reboot), on a fake clock. The schedule is driven without its goroutine: the test
// calls evaluate when the wait it returned is over, so every sequence is the same on every run.

const (
	propInterval = 30 * time.Minute
	propCapMB    = 40
	propRunBytes = 3_000_000
	// propLimit is the real time after which a sequence counts as hung (the mips run under QEMU
	// user mode takes many times the PC's).
	propLimit = 20 * time.Minute
)

// propWorld is one sequence's world: what outlives a restart of the daemon (the clock, the
// store as the stick, the engine) and the facts the checks need.
type propWorld struct {
	t      *testing.T
	rnd    *rand.Rand
	clk    *tclock.FakeClock
	store  *testStore
	links  *fakeLinks
	conf   speedconf.Settings
	line   string
	sync   bool
	r      *Runner
	dueAt  clock.Mono // when evaluate is called next
	inRun  atomic.Int32
	failed atomic.Bool
	limit  <-chan struct{} // the sequence's one real deadline: it only ends a hung test

	lifeStart  clock.Mono // this runner's begin
	lifeFresh  bool
	lifeRuns   int
	lastSched  clock.Mono // the last scheduled engine run's start in this life
	schedRuns  int
	personRuns int
	schedBytes uint64
}

func (w *propWorld) errorf(format string, args ...any) {
	w.failed.Store(true)
	w.t.Errorf(format, args...)
}

func (w *propWorld) Code() string { return "iperf3" }

// Run is the engine: it checks the properties at the start of every run, lets time pass as a
// test does, and reports the bytes it moved (never more than its budget).
func (w *propWorld) Run(_ context.Context, req speed.Request) (speed.Result, error) {
	if w.inRun.Add(1) != 1 {
		w.errorf("two engine runs at once")
	}
	defer w.inRun.Add(-1)
	now := w.clk.Mono()
	moved := uint64(propRunBytes)
	if req.Trigger == speed.TriggerScheduled {
		w.checkScheduled(req, now)
		moved = min(moved, req.Budget.MaxBytes)
		w.schedBytes += moved
		w.lastSched, w.lifeRuns, w.schedRuns = now, w.lifeRuns+1, w.schedRuns+1
	} else {
		w.personRuns++
		if !req.Budget.Unlimited {
			w.errorf("a person's run with a byte budget")
		}
	}
	w.clk.Advance(time.Duration(3+w.rnd.Intn(40)) * time.Second)
	res := okResult()
	res.Usage = speed.Usage{BytesDown: moved}
	return res, nil
}

// checkScheduled: the rules a scheduled engine run must have passed.
func (w *propWorld) checkScheduled(req speed.Request, now clock.Mono) {
	if w.line != "up" {
		w.errorf("a scheduled run while the line is %q", w.line)
	}
	if !w.lastSched.IsZero() && now.Sub(w.lastSched) < propInterval {
		w.errorf("two scheduled runs %v apart, the interval is %v", now.Sub(w.lastSched), propInterval)
	}
	since := now.Sub(w.lifeStart)
	if w.lifeRuns == 0 && (since < sched.FreshBoot || !w.lifeFresh && since < propInterval) {
		w.errorf("the first scheduled run %v after the start (fresh boot: %v)", since, w.lifeFresh)
	}
	if q := w.conf.Speedtest.ScheduleQuiet; q.Set && (!w.sync || q.Holds(sched.MinuteOf(w.clk.Wall().UTC()))) {
		w.errorf("a scheduled run with a quiet window %+v: synced %v, wall %v", q, w.sync, w.clk.Wall())
	}
	if !w.conf.Iperf.AutomatedEnabled {
		w.errorf("a scheduled run with the schedule off")
	}
	w.checkBudget(req.Budget)
}

// checkBudget: a scheduled run has a byte budget inside what the cap leaves at its start.
func (w *propWorld) checkBudget(b speed.Budget) {
	u, _ := w.store.UsageView()
	left := int64(propCapMB)*1_000_000 - u.PeriodBytes
	if b.Unlimited || !b.Decided || left <= 0 || int64(min(b.MaxBytes, 1<<62)) > left { // #nosec G115 -- bounded
		w.errorf("budget %+v with %d bytes left under the cap", b, left)
	}
}

// restart ends the runner and begins a new one on the same clock and store; reboot also makes
// a new boot with a random uptime.
func (w *propWorld) restart(reboot bool) {
	if w.r != nil {
		w.r.Close()
	}
	if reboot {
		w.clk.NewBoot(time.Duration(w.rnd.Intn(20*60)) * time.Second)
	}
	r, err := New(Options{Clock: w.clk, Engine: w, EngineVersion: "prop", Store: w.store, Links: w.links,
		Settings: func() speedconf.Settings { return w.conf }, Line: func() string { return w.line },
		Synced: func() (bool, bool) { return w.sync, true },
		Dial:   func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no dial") }})
	if err != nil {
		w.t.Fatal(err)
	}
	b, _ := w.clk.Boot()
	w.r, w.lifeStart, w.lifeRuns, w.lastSched = r, w.clk.Mono(), 0, clock.Mono{}
	w.lifeFresh = b.Ms < sched.FreshBoot.Milliseconds()
	wait, ok := r.begin()
	if !ok || wait <= 0 {
		w.t.Fatalf("begin: %v %v", wait, ok)
	}
	w.dueAt = w.clk.Mono().Add(wait)
}

// pass lets d pass, evaluating whenever the schedule's wait is over (as its loop does).
func (w *propWorld) pass(d time.Duration) {
	end := w.clk.Mono().Add(d)
	for {
		now := w.clk.Mono()
		for !now.Before(w.dueAt) {
			w.dueAt = w.clk.Mono().Add(w.r.evaluate())
			now = w.clk.Mono()
		}
		if !now.Before(end) {
			return
		}
		w.clk.Advance(min(end.Sub(now), w.dueAt.Sub(now)))
	}
}

// person is a person's run, waited for.
func (w *propWorld) person() {
	id, _, err := w.r.Submit()
	if err != nil {
		w.t.Fatalf("Submit: %v", err)
	}
	for { // one real deadline for the whole sequence (w.limit), not one per wait
		if v, ok := w.r.jobOf(id); ok && v.State == jobDone {
			return
		}
		select {
		case <-w.limit:
			w.t.Fatalf("the person's job %d never ended", id)
		default:
			runtime.Gosched()
		}
	}
}

// step is one random action.
func (w *propWorld) step() {
	switch n := w.rnd.Intn(100); {
	case n < 45:
		w.pass(time.Duration(1+w.rnd.Intn(45*60)) * time.Second)
	case n < 60:
		w.line = []string{"up", "up", "down", "losing", "unknown", ""}[w.rnd.Intn(6)]
	case n < 68:
		w.person()
	case n < 80:
		w.clk.StepWall([]time.Duration{12 * time.Second, -12 * time.Second, 3 * time.Hour, -3 * time.Hour, 25 * time.Hour,
			-56 * 365 * 24 * time.Hour, 56 * 365 * 24 * time.Hour}[w.rnd.Intn(7)])
	case n < 85:
		w.sync = !w.sync
	case n < 90:
		w.conf.Speedtest.ScheduleQuiet = speedconf.Window{}
		if w.rnd.Intn(2) == 0 {
			w.conf.Speedtest.ScheduleQuiet = speedconf.Window{Set: true, Start: w.rnd.Intn(1440), End: (w.rnd.Intn(1439) + 1)}
			if q := &w.conf.Speedtest.ScheduleQuiet; q.Start == q.End {
				q.End = (q.End + 1) % 1440
			}
		}
	case n < 93:
		w.conf.Iperf.AutomatedEnabled = !w.conf.Iperf.AutomatedEnabled
	case n < 97:
		w.restart(false)
	default:
		w.restart(true)
	}
}

func newPropWorld(t *testing.T, seed int64) *propWorld {
	t.Helper()
	clk := tclock.New(testStart(), time.UTC, tclock.WithUptime(time.Duration(seed%30)*time.Minute))
	st, err := speedstore.Open(speedstore.Options{Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	w := &propWorld{t: t, rnd: rand.New(rand.NewSource(seed)), clk: clk, store: &testStore{Store: st}, // #nosec G404 -- a test's seeded sequence
		links: &fakeLinks{step: 100}, conf: defaults(t), line: "up", sync: true}
	w.limit = tier.RealDeadline(t, propLimit).Done()
	w.conf.Speedtest.Iperf3IntervalMin = int64(propInterval / time.Minute)
	w.conf.Speedtest.ScheduleJitterPct = 10
	capConf(propCapMB)(&w.conf)
	return w
}

// M04B-R3, R5, R6, R7, R9, R10, R11: over random sequences: never two engine runs at once, never
// a scheduled run while the line is not up, in a quiet window, with the schedule off, closer
// than one interval to the one before, or sooner after a start than the restart rule allows;
// every scheduled run has a byte budget inside what the cap leaves at its start (the sum over a
// sequence is not checked here: the wall-clock steps of a sequence begin new cap periods; it is
// checked in TestSchedulePropertyReachesTheCap, which has none).
func TestScheduleProperty(t *testing.T) {
	seeds, steps := int64(60), 250
	if testing.Short() {
		seeds = 10
	}
	var runs, persons int
	for seed := int64(1); seed <= seeds; seed++ {
		w := newPropWorld(t, seed)
		w.restart(false)
		for range steps {
			w.step()
			if w.failed.Load() {
				t.Fatalf("seed %d", seed)
			}
		}
		w.r.Close()
		runs, persons = runs+w.schedRuns, persons+w.personRuns
	}
	if runs < int(seeds) || persons < int(seeds) { // the sequences must reach the engine, or the checks checked nothing
		t.Fatalf("%d scheduled and %d person's runs in %d sequences", runs, persons, seeds)
	}
	t.Logf("%d sequences of %d steps: %d scheduled runs, %d person's runs", seeds, steps, runs, persons)
}

// M04B-R7: forty intervals without a wall-clock step: the scheduled runs together stay under the
// cap, and in the end the cap admits no further run (the budget property is not vacuous).
func TestSchedulePropertyReachesTheCap(t *testing.T) {
	w := newPropWorld(t, 7)
	w.restart(false)
	for range 40 {
		w.pass(propInterval + 4*time.Minute)
	}
	w.r.Close()
	u, _ := w.store.UsageView()
	if w.schedRuns < 5 || w.schedBytes > propCapMB*1_000_000 || u.PeriodBytes > propCapMB*1_000_000 {
		t.Fatalf("%d scheduled runs, %d bytes counted under a cap of %d MB", w.schedRuns, u.PeriodBytes, propCapMB)
	}
	if st := budget.Admit(budget.Input{Origin: budget.OriginScheduled, Link: "wan0", Facts: budget.Facts{Class: budget.ClassWired},
		Settings: w.conf, Usage: u, Trust: speedstore.UsageTrust{PeriodKnown: true, DayKnown: true}, Overshoot: overshootOf(planOf(w.conf.Iperf))}); st.Reason == "" {
		t.Errorf("the cap still admits a run after %d runs: %+v", w.schedRuns, st)
	}
}
