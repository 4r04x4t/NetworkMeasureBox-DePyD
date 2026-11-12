package conformance

import (
	"context"
	"strings"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func fakeDriver() ClockDriver {
	at := time.Date(2026, time.November, 12, 8, 0, 0, 0, time.UTC)
	return ClockDriver{
		Kind:    Fake,
		New:     func(testing.TB) nmbclock.Clock { return clock.New(at, nil) },
		Advance: func(_ testing.TB, c nmbclock.Clock, d time.Duration) { c.(*clock.FakeClock).Advance(d) },
		Settle: func(t testing.TB, c nmbclock.Clock) {
			if err := c.(*clock.FakeClock).BlockUntilWaiters(1, 0); err != nil {
				t.Fatal(err)
			}
		},
		Unit:     time.Hour,
		NewBoot:  func(c nmbclock.Clock) { c.(*clock.FakeClock).NewBoot(time.Minute) },
		NewZoned: fakeZoned(func(f *clock.FakeClock) nmbclock.Clock { return f }),
	}
}

// fakeZoned makes a fake with the zone and database set, wrapped by wrap.
func fakeZoned(wrap func(*clock.FakeClock) nmbclock.Clock) func(testing.TB, string, nmbclock.ZoneDB) nmbclock.Clock {
	return func(t testing.TB, zone string, db nmbclock.ZoneDB) nmbclock.Clock {
		loc, err := clock.LoadZone(zone)
		if err != nil {
			t.Fatal(err)
		}
		f := clock.New(time.Date(2026, time.November, 12, 8, 0, 0, 0, time.UTC), nil, clock.WithZoneDB(db))
		f.SetLocation(loc)
		return wrap(f)
	}
}

// F-04d T-CLK-1 (fake half), 5.1.6: the clock suite passes on FakeClock, every case included.
func TestClockOnFake(t *testing.T) {
	ran := ClockSuite(t, fakeDriver())
	if len(ran) != len(clockCases(fakeDriver())) {
		t.Fatalf("ran %v", ran)
	}
}

// A fake-only case is listed as not applicable on a real implementation, not dropped silently.
func TestFakeOnlyCaseNotRunOnReal(t *testing.T) {
	d := fakeDriver()
	d.Kind = Real
	ran := ClockSuite(t, d)
	for _, n := range ran {
		if n == "BootAgeUnknownAcrossBoots" {
			t.Fatal("a fake-only case ran on the real kind")
		}
	}
	if len(ran) != len(clockCases(d))-1 {
		t.Fatalf("ran %v", ran)
	}
}

func TestValidateRefusesBadSuites(t *testing.T) {
	ok := func(testing.TB) {}
	bad := [][]Case{
		{{Name: "a", Run: ok}, {Name: "a", Run: ok}},
		{{Name: "with space", Run: ok}},
		{{Name: "nofunc"}},
		{{Name: "fakeonly", FakeOnly: true, Run: ok}},
	}
	for i, s := range bad {
		if err := Validate(s); err == nil {
			t.Errorf("suite %d accepted", i)
		}
	}
	if err := Validate([]Case{{Name: "x", Run: ok}}); err != nil {
		t.Fatal(err)
	}
	if Fake.String() != "fake" || Real.String() != "real" || !strings.HasPrefix(Kind(9).String(), "kind(") {
		t.Fatal("kind names")
	}
}

// broken wraps the fake so that one case can be run on a clock with a defect.
func broken(wrap func(*clock.FakeClock) nmbclock.Clock) ClockDriver {
	d := fakeDriver()
	inner := map[nmbclock.Clock]*clock.FakeClock{}
	d.New = func(testing.TB) nmbclock.Clock {
		f := clock.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
		c := wrap(f)
		inner[c] = f
		return c
	}
	d.Advance = func(_ testing.TB, c nmbclock.Clock, dur time.Duration) { inner[c].Advance(dur) }
	return d
}

// A broken clock fails the suite: early timers, a deadline that ignores its Mono, a zero Mono
// that never expires, and a ticker whose Reset keeps a stale tick are each caught.
func TestSuiteCatchesBrokenClock(t *testing.T) {
	for _, tc := range []struct {
		name string
		wrap func(*clock.FakeClock) nmbclock.Clock
		run  func(testing.TB, ClockDriver)
	}{
		{"early timer", func(f *clock.FakeClock) nmbclock.Clock { return early{f} }, caseOrder},
		{"deadline ignores Mono", func(f *clock.FakeClock) nmbclock.Clock { return lateDeadline{f} }, caseDeadline},
		{"zero Mono never expires", func(f *clock.FakeClock) nmbclock.Clock { return lateDeadline{f} }, caseBadDeadline},
		{"stale tick after Reset", func(f *clock.FakeClock) nmbclock.Clock { return staleTicker{f} }, caseTickerReset},
		{"zone without a database", func(f *clock.FakeClock) nmbclock.Clock { return zoneAlways{f} }, caseZoneDB},
	} {
		d := broken(tc.wrap)
		d.NewZoned = fakeZoned(tc.wrap)
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) { tc.run(tb, d) })
		if !rec.Failed() {
			t.Errorf("the suite passed a clock with %s", tc.name)
		}
	}
}

// zoneAlways is a clock that answers its zone whether or not the zone database is present: the
// state the round 2 finding saw in the fake, which the real clock cannot reach.
type zoneAlways struct{ *clock.FakeClock }

func (z zoneAlways) Location() (*time.Location, bool) {
	if loc, ok := z.FakeClock.Location(); ok {
		return loc, true
	}
	if zi := z.ZoneInfo(); zi.ZoneKnown {
		loc, err := clock.LoadZone(zi.Zone)
		return loc, err == nil
	}
	return time.UTC, false
}

// early is a clock whose timers fire after half their time.
type early struct{ *clock.FakeClock }

func (e early) NewTimer(d time.Duration) nmbclock.Timer { return e.FakeClock.NewTimer(d / 2) }

// lateDeadline is a clock whose WithDeadline waits a day whatever the Mono.
type lateDeadline struct{ *clock.FakeClock }

func (l lateDeadline) WithDeadline(ctx context.Context, _ nmbclock.Mono) (context.Context, context.CancelFunc) {
	return l.WithTimeout(ctx, 24*time.Hour)
}

// staleTicker is a clock whose tickers keep a tick of the old schedule across Reset.
type staleTicker struct{ *clock.FakeClock }

func (s staleTicker) NewTicker(d time.Duration) nmbclock.Ticker {
	return &keepTick{Ticker: s.FakeClock.NewTicker(d), c: make(chan time.Time, 1)}
}

// keepTick forwards ticks but holds one back over Reset.
type keepTick struct {
	nmbclock.Ticker
	c chan time.Time
}

func (k *keepTick) C() <-chan time.Time {
	select {
	case v := <-k.Ticker.C():
		select {
		case k.c <- v:
		default:
		}
	default:
	}
	return k.c
}

func (k *keepTick) Reset(d time.Duration) {
	_ = k.C()
	k.Ticker.Reset(d)
}
