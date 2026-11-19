package clock

import (
	"context"
	"errors"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// start is the fixed instant every test starts at (UTC); no test reads the real wall clock.
func start() time.Time { return time.Date(2026, time.November, 12, 9, 59, 30, 0, time.UTC) }

func received(ch <-chan time.Time) (time.Time, bool) {
	select {
	case v := <-ch:
		return v, true
	default:
		return time.Time{}, false
	}
}

// REQ-RM-1055: timers fire in due order, each with its own instant, when the test advances: a
// timer delivers its due time (made out of order: 3 s, 1 s, 2 s), and every AfterFunc runs. The
// order in which AfterFunc functions start is the engine's (TestAdvanceFiresEntriesInDueOrder):
// each runs on its own goroutine, as in the time package, so the order they finish in is not
// defined and not asserted here.
func TestAdvanceFiresTimersInOrder(t *testing.T) {
	c := New(start(), nil)
	fired := make(chan time.Duration, 3)
	dues := []time.Duration{3 * time.Second, time.Second, 2 * time.Second}
	var timers []nmbclock.Timer
	for _, d := range dues {
		d := d
		c.AfterFunc(d, func() { fired <- d })
		timers = append(timers, c.NewTimer(d))
	}
	c.Advance(5 * time.Second)
	ran := map[time.Duration]bool{}
	for range dues {
		ran[<-fired] = true
	}
	for i, d := range dues {
		v, ok := received(timers[i].C())
		if !ok || !v.Equal(start().Add(d)) {
			t.Errorf("timer due at %v delivered %v, %v; want its own due instant", d, v, ok)
		}
		if !ran[d] {
			t.Errorf("the AfterFunc due at %v did not run", d)
		}
	}
	if !c.Wall().Equal(start().Add(5 * time.Second)) {
		t.Fatalf("wall %v", c.Wall())
	}
}

// Ties fire in creation order; a timer with d <= 0 fires at once.
func TestTiesInCreationOrderAndZeroFiresAtOnce(t *testing.T) {
	c := New(start(), nil)
	z := c.NewTimer(0)
	if _, ok := received(z.C()); !ok {
		t.Fatal("NewTimer(0) did not fire at once")
	}
	var order []int
	c.mu.Lock()
	for i := 0; i < 5; i++ {
		i := i
		c.addLocked(&entry{fire: func(time.Time) { order = append(order, i) }}, time.Second)
	}
	c.mu.Unlock()
	c.Advance(time.Second)
	for i, v := range order {
		if v != i {
			t.Fatalf("tied entries fired in order %v", order)
		}
	}
	if len(order) != 5 {
		t.Fatalf("fired %v", order)
	}
}

// REQ-RM-1055, KF-0052: a wall step moves only the wall and fires nothing.
func TestStepWallDoesNotFireTimers(t *testing.T) {
	c := New(start(), nil)
	tm := c.NewTimer(time.Minute)
	b0, _ := c.Boot()
	c.StepWall(time.Hour)
	if _, ok := received(tm.C()); ok {
		t.Fatal("a wall step fired a timer")
	}
	b1, _ := c.Boot()
	if b1 != b0 || !c.Wall().Equal(start().Add(time.Hour)) {
		t.Fatalf("boot %v -> %v, wall %v", b0, b1, c.Wall())
	}
}

// KF-0222: a backward wall step keeps in-process and boot time moving forward only.
func TestStepWallBackwardKeepsMono(t *testing.T) {
	c := New(start(), nil)
	m0, _ := c.Monotonic()
	mono0 := c.Mono()
	c.StepWall(-24 * time.Hour)
	c.Advance(time.Second)
	m1, _ := c.Monotonic()
	if m1-m0 != time.Second || !c.Wall().Equal(start().Add(-24*time.Hour+time.Second)) {
		t.Fatalf("monotonic moved %v, wall %v", m1-m0, c.Wall())
	}
	if got := c.Mono().Sub(mono0); got != time.Second || !c.Mono().After(mono0) {
		t.Fatalf("Mono moved %v across a backward wall step, want 1s", got)
	}
}

// F-04b 6: a step over 1 s appears on ClockSteps, one of 1 s or less does not.
func TestStepWallEmitsClockStep(t *testing.T) {
	c := New(start(), nil)
	c.StepWall(time.Second)
	c.StepWall(-500 * time.Millisecond)
	select {
	case s := <-c.ClockSteps():
		t.Fatalf("a small step was reported: %+v", s)
	default:
	}
	c.StepWall(time.Hour)
	select {
	case s := <-c.ClockSteps():
		if s.Delta != time.Hour || !s.Wall.Equal(c.Wall()) || s.Boot.Boot != "00000001" {
			t.Fatalf("step %+v", s)
		}
	default:
		t.Fatal("a one-hour step was not reported")
	}
}

// F-04c 6: a reboot changes the boot id, resets boottime and drops pending timers.
func TestNewBootChangesBootID(t *testing.T) {
	c := New(start(), nil)
	id1, _ := c.BootID()
	tm := c.NewTimer(time.Minute)
	c.NewBoot(20 * time.Second)
	id2, _ := c.BootID()
	bt, _ := c.Boottime()
	if id1 == id2 || bt != 20*time.Second || c.Pending() != 0 {
		t.Fatalf("boot ids %s %s, boottime %v, pending %d", id1, id2, bt, c.Pending())
	}
	c.Advance(time.Hour)
	if _, ok := received(tm.C()); ok {
		t.Fatal("a timer of the old boot fired")
	}
}

// F-04d 4.9.5: Boot() is 8 hex digits of BootID() and Boottime() in milliseconds.
func TestBootStampIsBoottimeMs(t *testing.T) {
	c := New(start(), nil, WithUptime(90*time.Second+1500*time.Microsecond))
	c.Advance(10 * time.Millisecond)
	b, ok := c.Boot()
	id, _ := c.BootID()
	bt, _ := c.Boottime()
	if !ok || b.Boot != id[:8] || b.Ms != bt.Milliseconds() || b.Ms != 90011 {
		t.Fatalf("boot %+v, id %s, boottime %v", b, id, bt)
	}
}

func TestBootUnknown(t *testing.T) {
	c := New(start(), nil, WithBootUnknown())
	if _, ok := c.Boot(); ok {
		t.Fatal("Boot known")
	}
	if _, ok := c.BootID(); ok {
		t.Fatal("BootID known")
	}
	if _, ok := c.Boottime(); ok {
		t.Fatal("Boottime known")
	}
}

// F-04d 4.9.5: a suspend moves boottime and the wall, not monotonic time, and fires nothing.
func TestSuspendMovesBootNotMono(t *testing.T) {
	c := New(start(), nil)
	tm := c.NewTimer(time.Second)
	m0, _ := c.Monotonic()
	b0, _ := c.Boot()
	mono0 := c.Mono()
	c.Suspend(time.Hour)
	m1, _ := c.Monotonic()
	b1, _ := c.Boot()
	age, ok := nmbclock.Age(b0, b1)
	if m1 != m0 || !ok || age != time.Hour {
		t.Fatalf("monotonic %v -> %v, age %v %v", m0, m1, age, ok)
	}
	if c.Mono() != mono0 {
		t.Fatal("a suspend moved Mono (F-04d 4.9.5: in-process durations exclude it)")
	}
	if _, fired := received(tm.C()); fired {
		t.Fatal("a suspend fired a timer")
	}
}

func TestAgeUnknownAcrossBoots(t *testing.T) {
	c := New(start(), nil)
	b0, _ := c.Boot()
	c.NewBoot(time.Hour)
	b1, _ := c.Boot()
	if _, ok := nmbclock.Age(b0, b1); ok {
		t.Fatal("an age across two boots is known")
	}
	if _, ok := nmbclock.Age(b1, nmbclock.BootStamp{Boot: b1.Boot, Ms: b1.Ms - 1}); ok {
		t.Fatal("a negative age is known")
	}
}

func TestAfterFuncFiresAndStops(t *testing.T) {
	c := New(start(), nil)
	ran := make(chan struct{}, 2)
	stopLater := c.AfterFunc(2*time.Second, func() { ran <- struct{}{} })
	stopNow := c.AfterFunc(time.Second, func() { ran <- struct{}{} })
	if !stopNow() {
		t.Fatal("stop before firing reported false")
	}
	c.Advance(3 * time.Second)
	<-ran
	if stopLater() {
		t.Fatal("stop after firing reported true")
	}
	select {
	case <-ran:
		t.Fatal("the stopped function ran")
	default:
	}
}

// F-04d 4.9.5: the fake context expires on Advance and reports no real deadline.
func TestFakeContextHasNoRealDeadline(t *testing.T) {
	c := New(start(), nil)
	ctx, cancel := c.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("the fake context reports a deadline")
	}
	c.Advance(4 * time.Second)
	if ctx.Err() != nil {
		t.Fatal("expired early")
	}
	c.Advance(time.Second)
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("err %v", ctx.Err())
	}
}

func TestWithTimeoutCancelAndParent(t *testing.T) {
	c := New(start(), nil)
	ctx, cancel := c.WithTimeout(context.Background(), time.Hour)
	cancel()
	if !errors.Is(ctx.Err(), context.Canceled) || c.Pending() != 0 {
		t.Fatalf("err %v pending %d", ctx.Err(), c.Pending())
	}
	parent, pcancel := context.WithCancel(context.Background())
	child, ccancel := c.WithTimeout(parent, time.Hour)
	defer ccancel()
	pcancel()
	<-child.Done()
	if !errors.Is(child.Err(), context.Canceled) {
		t.Fatalf("child err %v", child.Err())
	}
}

func TestLocationFalseWithoutZone(t *testing.T) {
	c := New(start(), nil)
	loc, ok := c.Location()
	if ok || loc != time.UTC || c.ZoneInfo().ZoneKnown {
		t.Fatalf("location %v %v", loc, ok)
	}
}

func TestLocationChangeKeepsInstant(t *testing.T) {
	berlin, err := LoadZone("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	c := New(start(), nil, WithZoneDB(FixtureZoneDB()))
	w0 := c.Wall()
	c.SetLocation(berlin)
	loc, ok := c.Location()
	if !ok || loc.String() != "Europe/Berlin" || !c.Wall().Equal(w0) || c.ZoneInfo().Zone != "Europe/Berlin" {
		t.Fatalf("location %v %v, wall %v", loc, ok, c.Wall())
	}
	c.NoLocation()
	if _, ok := c.Location(); ok {
		t.Fatal("NoLocation kept a zone")
	}
}

func TestSleepCancelled(t *testing.T) {
	c := New(start(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- c.Sleep(ctx, time.Hour) }()
	if err := c.BlockUntilWaiters(1, 0); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Sleep returned %v", err)
	}
	go func() { errc <- c.Sleep(context.Background(), time.Minute) }()
	if err := c.BlockUntilWaiters(1, 0); err != nil {
		t.Fatal(err)
	}
	c.Advance(time.Minute)
	if err := <-errc; err != nil {
		t.Fatalf("Sleep after Advance: %v", err)
	}
	if c.Waiters() != 0 || c.Pending() != 0 {
		t.Fatalf("waiters %d pending %d", c.Waiters(), c.Pending())
	}
}

// A ticker keeps one tick for a slow reader and drops the rest (no backlog).
func TestTickerDropsMissedTicks(t *testing.T) {
	c := New(start(), nil)
	tk := c.NewTicker(time.Second)
	c.Advance(10 * time.Second)
	v, ok := received(tk.C())
	if !ok || !v.Equal(start().Add(time.Second)) {
		t.Fatalf("first tick %v %v", v, ok)
	}
	if _, ok := received(tk.C()); ok {
		t.Fatal("a backlog of ticks")
	}
	c.Advance(time.Second)
	if v, ok := received(tk.C()); !ok || !v.Equal(start().Add(11*time.Second)) {
		t.Fatalf("next tick %v %v", v, ok)
	}
	tk.Stop()
	c.Advance(time.Hour)
	if _, ok := received(tk.C()); ok {
		t.Fatal("tick after Stop")
	}
}

// F-04d 4.9.5 (no backlog), review round 3: the rule holds across separate Advance calls too. Two
// Advance(1s) calls without a read leave one tick, the first; the second was dropped.
func TestTickerNoBacklogAcrossAdvances(t *testing.T) {
	c := New(start(), nil)
	tk := c.NewTicker(time.Second)
	defer tk.Stop()
	for range 3 {
		c.Advance(time.Second)
	}
	if v, ok := received(tk.C()); !ok || !v.Equal(start().Add(time.Second)) {
		t.Fatalf("kept tick %v %v, want the first", v, ok)
	}
	if v, ok := received(tk.C()); ok {
		t.Fatalf("a backlog: a second tick %v", v)
	}
	c.Advance(time.Second)
	if v, ok := received(tk.C()); !ok || !v.Equal(start().Add(4*time.Second)) {
		t.Fatalf("next tick %v %v", v, ok)
	}
}

func TestTimerStopAndReset(t *testing.T) {
	c := New(start(), nil)
	tm := c.NewTimer(time.Second)
	c.Advance(time.Second)
	if tm.Stop() {
		t.Fatal("Stop after firing reported true")
	}
	if _, ok := received(tm.C()); ok {
		t.Fatal("a stale value after Stop")
	}
	if tm.Reset(time.Minute) {
		t.Fatal("Reset of a stopped timer reported active")
	}
	if !tm.Reset(2 * time.Minute) {
		t.Fatal("Reset of a pending timer reported inactive")
	}
	c.Advance(time.Minute)
	if _, ok := received(tm.C()); ok {
		t.Fatal("fired at the old schedule")
	}
	c.Advance(time.Minute)
	if _, ok := received(tm.C()); !ok {
		t.Fatal("did not fire at the new schedule")
	}
}

// REQ-RM-1055: 100 virtual hours of ticks take well under a second of real time. The ticker ticks
// every virtual minute: 6,000 ticks, each a step of the fake's own loop, so even arm v7 under QEMU
// user mode on a loaded PC stays far below the bound, while any real wait tied to the virtual
// time (a thousandth of it is six minutes) breaks it. With a tick every virtual second the loop
// took 1.003 s under qemu-arm-static with a load of 12 (F-06b review round 2).
func TestNoRealSleep(t *testing.T) {
	real0 := time.Now()
	c := New(start(), nil)
	tk := c.NewTicker(time.Minute)
	for i := 0; i < 100; i++ {
		c.Advance(time.Hour)
		<-tk.C()
	}
	if el := time.Since(real0); el > time.Second {
		t.Fatalf("100 virtual hours took %v of real time", el)
	}
}

func TestDefaultUptimeNotZero(t *testing.T) {
	c := New(start(), nil)
	if bt, _ := c.Boottime(); bt != DefaultUptime || bt == 0 {
		t.Fatalf("boottime %v", bt)
	}
	if m, _ := c.Monotonic(); m != DefaultUptime {
		t.Fatalf("monotonic %v", m)
	}
}

// ClockSync starts as not synced (the fail-safe answer) and answers what the test sets.
func TestClockSyncSettable(t *testing.T) {
	c := New(start(), nil)
	if s := c.ClockSync(); s.Synced || s.MaxErrorKnown {
		t.Fatalf("default %+v, want not synced without an error figure", s)
	}
	c.SetSync(true, -1)
	if s := c.ClockSync(); !s.Synced || s.MaxErrorKnown {
		t.Fatalf("after SetSync(true, -1) %+v", s)
	}
	c.SetSync(false, 1500)
	if s := c.ClockSync(); s.Synced || !s.MaxErrorKnown || s.MaxErrorUs != 1500 || s.Source != "" {
		t.Fatalf("after SetSync %+v", s)
	}
	c.SetSyncSource("ntp")
	c.SetSync(true, 20)
	if s := c.ClockSync(); s.Source != "ntp" || !s.Synced {
		t.Fatalf("the source was not kept: %+v", s)
	}
}

func TestBlockUntilWaitersTimesOut(t *testing.T) {
	c := New(start(), nil)
	if err := c.BlockUntilWaiters(1, 20*time.Millisecond); err == nil {
		t.Fatal("no error without a waiter")
	}
}
