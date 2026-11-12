package conformance

import (
	"context"
	"errors"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
)

// caseMono: Mono moves with the clock, orders within the clock, and gives nothing against the
// zero Mono (F-04d 4.9.5, T-CLK-1).
func caseMono(t testing.TB, d ClockDriver) {
	c := d.New(t)
	m0 := c.Mono()
	d.Advance(t, c, d.Unit)
	m1 := c.Mono()
	if m1.Sub(m0) < d.Unit || !m1.After(m0) || m0.After(m1) {
		t.Fatalf("Mono moved %v after one unit of %v", m1.Sub(m0), d.Unit)
	}
	if m0.IsZero() || m1.Sub(nmbclock.Mono{}) != 0 {
		t.Fatal("a clock's Mono is zero or measurable against the zero Mono")
	}
}

// caseDeadline: WithDeadline on a Mono of this clock is done once the clock passes it, with
// DeadlineExceeded, and not before.
func caseDeadline(t testing.TB, d ClockDriver) {
	c := d.New(t)
	ctx, cancel := c.WithDeadline(context.Background(), c.Mono().Add(2*d.Unit))
	defer cancel()
	d.Advance(t, c, d.Unit)
	if ctx.Err() != nil {
		t.Fatalf("done after half its time: %v", ctx.Err())
	}
	d.Advance(t, c, 2*d.Unit)
	waitDone(ctx, t, d, c)
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("err %v, want DeadlineExceeded", ctx.Err())
	}
}

// caseBadDeadline (O-F04-434): a zero Mono or a Mono of another source cannot be honoured, so
// the context is done at once with DeadlineExceeded; the caller never waits without a bound.
func caseBadDeadline(t testing.TB, d ClockDriver) {
	c := d.New(t)
	for name, m := range map[string]nmbclock.Mono{
		"zero":    {},
		"foreign": nmbclock.NewManualSource().Mono(time.Hour),
	} {
		ctx, cancel := c.WithDeadline(context.Background(), m)
		select {
		case <-ctx.Done():
		default:
			cancel()
			t.Fatalf("a deadline on a %s Mono is not done at once", name)
		}
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("%s Mono: err %v, want DeadlineExceeded", name, ctx.Err())
		}
		cancel()
	}
}

// caseTickerReset: after Reset no tick of the old schedule is received, and the next tick comes
// one new period after the reset (O-F04-432 shape).
func caseTickerReset(t testing.TB, d ClockDriver) {
	c := d.New(t)
	tk := c.NewTicker(d.Unit)
	defer tk.Stop()
	d.Advance(t, c, d.Unit+d.Unit/2)
	tk.Reset(4 * d.Unit)
	if got(tk.C()) {
		t.Fatal("a tick of the old schedule after Reset")
	}
	d.Advance(t, c, 2*d.Unit)
	if got(tk.C()) {
		t.Fatal("a tick on the old period after Reset")
	}
	d.Advance(t, c, 3*d.Unit)
	if !got(tk.C()) {
		t.Fatal("no tick one new period after Reset")
	}
}

// waitDone gives a real clock one more unit to deliver a deadline that has passed.
func waitDone(ctx context.Context, t testing.TB, d ClockDriver, c nmbclock.Clock) {
	select {
	case <-ctx.Done():
		return
	default:
	}
	d.Advance(t, c, d.Unit)
	select {
	case <-ctx.Done():
	default:
		t.Fatal("not done after its deadline passed")
	}
}

// zoneCase is a fixture zone of the test bed with a DST rule (F-04f 4.5.4 uses it too).
const zoneCase = "Europe/Berlin"

// caseZoneDB: Location() answers the zone only when the zone database is present; with the
// database absent it is UTC and false although a zone is set (F-04d 4.9.5, the Location row;
// F-04f 4.5.4 "no zone database: UTC +00:00"). ZoneInfo reports the same database.
func caseZoneDB(t testing.TB, d ClockDriver) {
	if d.NewZoned == nil {
		t.Fatal("the driver has no NewZoned: the zone database case cannot run")
	}
	absent := nmbclock.ZoneDB{Present: false, Kind: "posix_tz"}
	c := d.NewZoned(t, zoneCase, absent)
	if loc, ok := c.Location(); ok || loc != time.UTC {
		t.Fatalf("without a zone database Location() = %v, %v; want UTC, false", loc, ok)
	}
	if zi := c.ZoneInfo(); zi.Database != absent {
		t.Fatalf("ZoneInfo database %+v, want %+v", zi.Database, absent)
	}
	present := nmbclock.ZoneDB{Present: true, Path: "/usr/share/zoneinfo", Version: "2026c", Kind: "tzif"}
	c = d.NewZoned(t, zoneCase, present)
	if loc, ok := c.Location(); !ok || loc.String() != zoneCase {
		t.Fatalf("with the database Location() = %v, %v; want %s, true", loc, ok, zoneCase)
	}
}
