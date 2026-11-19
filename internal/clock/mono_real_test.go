package clock_test

import (
	"context"
	"math"
	"testing"
	"time"

	"nmb/internal/clock"
	fake "nmb/internal/testbed/clock"
)

// T-C05-21: Monos of two real clocks, and of a real clock and a ManualSource, are not comparable;
// a real clock's Mono is not zero.
func TestRealMonosOfTwoSourcesHaveNoOrder(t *testing.T) {
	a, b := clock.New(nil, nil), clock.New(nil, nil)
	ma, mb := a.Mono(), b.Mono()
	mm := clock.NewManualSource().Mono(time.Hour)
	if ma.IsZero() || mb.IsZero() {
		t.Fatal("a real clock's Mono is zero")
	}
	for _, p := range [][2]clock.Mono{{ma, mb}, {mb, ma}, {ma, mm}, {mm, ma}} {
		if p[0].Sub(p[1]) != 0 || p[0].Before(p[1]) || p[0].After(p[1]) {
			t.Fatal("Monos of two sources were compared")
		}
	}
}

// T-C05-21, real half: Boot() moves with Mono, and Boot().Ms is the BootSource's boottime, not
// an offset from the Mono origin.
func TestRealBootMovesWithMono(t *testing.T) {
	src := clock.NewMonoBoot(90 * time.Second)
	c := clock.New(src, nil)
	before, _ := src.Boottime()
	b0, ok := c.Boot()
	after, _ := src.Boottime()
	if !ok || b0.Boot != clock.TestBootID[:8] {
		t.Fatalf("boot %+v %v", b0, ok)
	}
	if b0.Ms < before.Milliseconds() || b0.Ms > after.Milliseconds() {
		t.Fatalf("Boot().Ms %d not within the source's %v..%v", b0.Ms, before, after)
	}
	// A preemption between the readings adds error on a loaded machine, so three tries are
	// allowed; a clock whose Boot() does not follow Mono fails all three.
	var diff int64
	for try := 0; try < 3; try++ {
		b0, _ := c.Boot()
		m0 := c.Mono()
		if err := c.Sleep(context.Background(), 50*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		b1, _ := c.Boot()
		dm := c.Mono().Sub(m0).Milliseconds()
		if diff = (b1.Ms - b0.Ms) - dm; diff >= -5 && diff <= 5 {
			return
		}
	}
	t.Fatalf("boot and Mono differ by %d ms over 50 ms", diff)
}

// T-C05-21, fake half: the same comparison is exact on FakeClock, and its Mono origin is not
// its boottime.
func TestFakeBootMovesWithMono(t *testing.T) {
	f := fake.New(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC), nil, fake.WithUptime(90*time.Second))
	b0, _ := f.Boot()
	m0 := f.Mono()
	f.Advance(50 * time.Millisecond)
	b1, _ := f.Boot()
	if b1.Ms-b0.Ms != f.Mono().Sub(m0).Milliseconds() || b0.Ms == 0 {
		t.Fatalf("boot %d..%d", b0.Ms, b1.Ms)
	}
}

// New never fails: a nil or unknowing BootSource gives no boot stamp; a malformed boot id too.
func TestRealBootUnknown(t *testing.T) {
	if _, ok := clock.New(nil, nil).Boot(); ok {
		t.Fatal("a clock without a BootSource knows its boot")
	}
	for _, id := range []string{"", "0123", "0123ABCD-0000", "zzzzzzzz-0000"} {
		if _, ok := clock.New(idSource{clock.NewMonoBoot(time.Hour), id}, nil).Boot(); ok {
			t.Fatalf("boot id %q gave a boot stamp", id)
		}
	}
}

type idSource struct {
	*clock.MonoBoot
	id string
}

func (s idSource) BootID() (string, bool) { return s.id, s.id != "" }

// T-C05-19: Mono arithmetic near the int64 limit and boot stamps above 2^31 ms do not overflow
// (run in the gate under QEMU arm v7 as well).
func TestLargeValues(t *testing.T) {
	c := clock.New(nil, nil)
	far := c.Mono().Add(time.Duration(math.MaxInt64))
	if !far.After(c.Mono()) || !far.Add(time.Hour).After(c.Mono()) || far.Add(time.Hour).Before(far) {
		t.Fatal("Add wrapped around near the limit")
	}
	if c.Mono().Sub(far) >= 0 {
		t.Fatal("Sub from a far Mono is not negative")
	}
	const days30 = int64(30 * 24 * time.Hour / time.Millisecond) // above 2^31
	a := clock.BootStamp{Boot: "0123abcd", Ms: days30}
	d, ok := clock.Age(a, clock.BootStamp{Boot: "0123abcd", Ms: days30 + 1500})
	if !ok || d != 1500*time.Millisecond {
		t.Fatalf("age %v %v", d, ok)
	}
	b, ok := clock.New(clock.NewMonoBoot(30*24*time.Hour), nil).Boot()
	if !ok || b.Ms < days30 {
		t.Fatalf("boot %+v", b)
	}
}

// A ticker with a period of zero or less panics, as in the time package.
func TestTickerRefusesNonPositive(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("NewTicker(0) did not panic")
		}
	}()
	clock.New(nil, nil).NewTicker(0)
}

// A timer of zero or less fires at once; Stop after the value was delivered reports false and
// empties the channel (Go 1.23 semantics: no stale value after Stop).
func TestTimerZeroFiresAtOnce(t *testing.T) {
	c := clock.New(nil, nil)
	tm := c.NewTimer(0)
	select {
	case <-tm.C():
	default:
		t.Fatal("NewTimer(0) has not fired at once")
	}
	tm2 := c.NewTimer(-time.Second)
	if tm2.Stop() {
		t.Fatal("Stop of a fired timer reported pending")
	}
	select {
	case <-tm2.C():
		t.Fatal("a value arrived after Stop")
	default:
	}
}
