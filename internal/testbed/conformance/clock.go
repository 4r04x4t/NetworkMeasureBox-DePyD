package conformance

import (
	"context"
	"errors"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
)

// ClockDriver makes and moves the clock under test. For the fake, Advance calls FakeClock.Advance
// and Unit can be an hour; for C-05's real clock, Advance waits real time and Unit is a few
// milliseconds (the whole suite under 1 s, F-06 5.1.6).
type ClockDriver struct {
	Kind    Kind
	New     func(t testing.TB) nmbclock.Clock
	Advance func(t testing.TB, c nmbclock.Clock, d time.Duration)
	// Settle waits until a goroutine of the case has reached Sleep (fake: BlockUntilWaiters;
	// real: a short real wait).
	Settle func(t testing.TB, c nmbclock.Clock)
	Unit   time.Duration
	// NewBoot reboots the clock (fake only).
	NewBoot func(c nmbclock.Clock)
	// NewZoned makes a clock whose zone source names zone and reports db as its zone database
	// (fake: WithZoneDB and SetLocation; real: clock.New with a test ZoneSource).
	NewZoned func(t testing.TB, zone string, db nmbclock.ZoneDB) nmbclock.Clock
}

// ClockSuite runs the clock cases on the driver's implementation: the Clock of F-04d 4.9.5
// (nmb/internal/clock.Clock), on the fake in the unit tier and on C-05's real clock (T-CLK-1).
func ClockSuite(t *testing.T, d ClockDriver) []string {
	t.Helper()
	return Run(t, d.Kind, clockCases(d))
}

func clockCases(d ClockDriver) []Case {
	return []Case{
		{Name: "TimersFireInOrder", Run: func(t testing.TB) { caseOrder(t, d) }},
		{Name: "TimerStopBeforeFire", Run: func(t testing.TB) { caseStop(t, d) }},
		{Name: "TickerDropsMissedTicks", Run: func(t testing.TB) { caseTicker(t, d) }},
		{Name: "TickerResetDropsOldSchedule", Run: func(t testing.TB) { caseTickerReset(t, d) }},
		{Name: "SleepCancelled", Run: func(t testing.TB) { caseSleepCancel(t, d) }},
		{Name: "AfterFuncStop", Run: func(t testing.TB) { caseAfterFunc(t, d) }},
		{Name: "WithTimeoutExpires", Run: func(t testing.TB) { caseTimeout(t, d) }},
		{Name: "MonoMovesWithTheClock", Run: func(t testing.TB) { caseMono(t, d) }},
		{Name: "WithDeadlineOnMonoExpires", Run: func(t testing.TB) { caseDeadline(t, d) }},
		{Name: "WithDeadlineZeroOrForeignMonoDoneAtOnce", Run: func(t testing.TB) { caseBadDeadline(t, d) }},
		{Name: "BootAgeWithinOneBoot", Run: func(t testing.TB) { caseBootAge(t, d) }},
		{Name: "LocationUTCWithoutZoneDatabase", Run: func(t testing.TB) { caseZoneDB(t, d) }},
		{Name: "BootAgeUnknownAcrossBoots", FakeOnly: true,
			Reason: "a real clock cannot reboot inside a test",
			Run:    func(t testing.TB) { caseAcrossBoots(t, d) }},
	}
}

func got(ch <-chan time.Time) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func caseOrder(t testing.TB, d ClockDriver) {
	c := d.New(t)
	late, early := c.NewTimer(2*d.Unit), c.NewTimer(d.Unit)
	d.Advance(t, c, d.Unit+d.Unit/2)
	if !got(early.C()) || got(late.C()) {
		t.Fatal("after 1.5 units the early timer must have fired and the late one not")
	}
	d.Advance(t, c, d.Unit)
	if !got(late.C()) {
		t.Fatal("the late timer did not fire")
	}
}

func caseStop(t testing.TB, d ClockDriver) {
	c := d.New(t)
	tm := c.NewTimer(d.Unit)
	if !tm.Stop() {
		t.Fatal("Stop of a pending timer reported false")
	}
	d.Advance(t, c, 2*d.Unit)
	if got(tm.C()) || tm.Stop() {
		t.Fatal("a stopped timer fired or reported pending")
	}
}

func caseTicker(t testing.TB, d ClockDriver) {
	c := d.New(t)
	tk := c.NewTicker(d.Unit)
	defer tk.Stop()
	d.Advance(t, c, 5*d.Unit+d.Unit/2)
	if !got(tk.C()) {
		t.Fatal("no tick kept for a slow reader")
	}
	if got(tk.C()) {
		t.Fatal("ticks were queued for a slow reader")
	}
}

func caseSleepCancel(t testing.TB, d ClockDriver) {
	c := d.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- c.Sleep(ctx, 1000*d.Unit) }()
	d.Settle(t, c)
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Sleep returned %v, want context.Canceled", err)
	}
}

func caseAfterFunc(t testing.TB, d ClockDriver) {
	c := d.New(t)
	ran := make(chan struct{}, 1)
	stop := c.AfterFunc(d.Unit, func() { ran <- struct{}{} })
	if !stop() {
		t.Fatal("stop before the call reported false")
	}
	d.Advance(t, c, 2*d.Unit)
	select {
	case <-ran:
		t.Fatal("a stopped AfterFunc ran")
	default:
	}
}

func caseTimeout(t testing.TB, d ClockDriver) {
	c := d.New(t)
	ctx, cancel := c.WithTimeout(context.Background(), d.Unit)
	defer cancel()
	d.Advance(t, c, 2*d.Unit)
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("err %v, want DeadlineExceeded", ctx.Err())
	}
}

func caseBootAge(t testing.TB, d ClockDriver) {
	c := d.New(t)
	b0, ok0 := c.Boot()
	d.Advance(t, c, d.Unit)
	b1, ok1 := c.Boot()
	if !ok0 || !ok1 {
		t.Fatal("boot stamp unknown")
	}
	age, ok := nmbclock.Age(b0, b1)
	if !ok || age < d.Unit-time.Millisecond {
		t.Fatalf("age %v %v after one unit of %v", age, ok, d.Unit)
	}
}

func caseAcrossBoots(t testing.TB, d ClockDriver) {
	c := d.New(t)
	b0, _ := c.Boot()
	d.NewBoot(c)
	b1, _ := c.Boot()
	if _, ok := nmbclock.Age(b0, b1); ok {
		t.Fatal("an age across two boots is known")
	}
}
