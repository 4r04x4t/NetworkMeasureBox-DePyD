package clock

import (
	"context"
	"errors"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
)

// F-04d 4.9.5: the fake's Mono has its own origin, not boottime's. Code that derives mono_ms
// from a Mono gets a wrong value under the fake too (C-05's T-C05-21): the Mono at the start and
// the boot stamp's milliseconds differ, and a Mono cannot be measured against the zero Mono.
func TestMonoOriginIsNotBoottime(t *testing.T) {
	c := New(start(), nil, WithUptime(90*time.Second))
	m0 := c.Mono()
	c.Advance(5 * time.Second)
	m1 := c.Mono()
	b, ok := c.Boot()
	if !ok {
		t.Fatal("boot unknown")
	}
	if got := m1.Sub(m0); got != 5*time.Second {
		t.Fatalf("Mono moved %v, want 5s", got)
	}
	if m1.Sub(nmbclock.Mono{}) != 0 {
		t.Fatal("a Mono can be measured against the zero Mono")
	}
	if derived := m1.Sub(m0).Milliseconds(); derived == b.Ms {
		t.Fatalf("a duration from the Mono origin equals Boot().Ms (%d): the origins coincide", b.Ms)
	}
	if b.Ms != (95 * time.Second).Milliseconds() {
		t.Fatalf("Boot().Ms %d, want 95000", b.Ms)
	}
	other := New(start(), nil, WithUptime(90*time.Second))
	if other.Mono().Sub(m0) != 0 || other.Mono().After(m0) {
		t.Fatal("two fakes share a Mono origin")
	}
}

// F-04d 4.9.5: WithDeadline on a Mono of this clock expires when Advance reaches it, and the fake
// deadline is not reported.
func TestWithDeadlineOnMonoExpiresOnAdvance(t *testing.T) {
	c := New(start(), nil)
	ctx, cancel := c.WithDeadline(context.Background(), c.Mono().Add(10*time.Second))
	defer cancel()
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("the fake deadline is reported")
	}
	c.Advance(9 * time.Second)
	if ctx.Err() != nil {
		t.Fatal("expired before its Mono")
	}
	c.Advance(time.Second)
	select {
	case <-ctx.Done():
	default:
		t.Fatal("not done when Advance reached its Mono")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) || c.BadDeadlines() != 0 {
		t.Fatalf("err %v, bad deadlines %d", ctx.Err(), c.BadDeadlines())
	}
}

// O-F04-434: a zero Mono, a Mono of another source and one already passed give a context that is
// done at once with DeadlineExceeded; the first two are counted as programming errors.
func TestWithDeadlineZeroOrForeignMonoExpiresAtOnce(t *testing.T) {
	c := New(start(), nil)
	past := c.Mono()
	c.Advance(time.Second)
	cases := []struct {
		name string
		m    nmbclock.Mono
		bad  int
	}{
		{"zero", nmbclock.Mono{}, 1},
		{"foreign", nmbclock.NewManualSource().Mono(time.Hour), 2},
		{"passed", past, 2},
		{"now", c.Mono(), 2},
	}
	for _, tc := range cases {
		ctx, cancel := c.WithDeadline(context.Background(), tc.m)
		select {
		case <-ctx.Done():
		default:
			t.Fatalf("%s: the context is not done at once", tc.name)
		}
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("%s: err %v", tc.name, ctx.Err())
		}
		if c.BadDeadlines() != tc.bad {
			t.Fatalf("%s: bad deadlines %d, want %d", tc.name, c.BadDeadlines(), tc.bad)
		}
		cancel()
	}
	if c.Pending() != 0 {
		t.Fatalf("pending %d after the expired deadlines", c.Pending())
	}
}

// F-04d 4.9.5: Location is UTC and false when the zone database is absent, even with a zone set:
// the real clock can never show a zone it cannot load (F-04f 4.5.4, "no zone database").
func TestLocationFalseWithoutZoneDatabase(t *testing.T) {
	berlin, err := LoadZone("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	c := New(start(), berlin)
	if loc, ok := c.Location(); ok || loc != time.UTC {
		t.Fatalf("zone set, no database: %v %v, want UTC false", loc, ok)
	}
	if zi := c.ZoneInfo(); zi.Zone != "Europe/Berlin" || !zi.ZoneKnown || zi.Database.Present {
		t.Fatalf("zone info %+v", zi)
	}
	c = New(start(), berlin, WithZoneDB(FixtureZoneDB()))
	if loc, ok := c.Location(); !ok || loc != berlin {
		t.Fatalf("with a database: %v %v", loc, ok)
	}
	c.NoZoneDatabase()
	if loc, ok := c.Location(); ok || loc != time.UTC {
		t.Fatalf("after NoZoneDatabase: %v %v", loc, ok)
	}
	posix := New(start(), berlin, WithZoneDB(ZoneDB{Present: false, Kind: "posix_tz"}))
	if _, ok := posix.Location(); ok {
		t.Fatal("an OpenWrt-like base (POSIX TZ only) showed an IANA zone")
	}
}

// F-04d 4.9.5: version is a tz_version or absent, never kept as given.
func TestZoneDatabaseVersionIsTzVersion(t *testing.T) {
	c := New(start(), nil)
	for v, want := range map[string]string{
		"2026c": "2026c", "2026ab": "2026ab", "2026": "", "2026C": "", "2026abc": "",
		"# version 2026c": "", "2026c\n": "", "": "",
	} {
		c.WithZoneDatabase("/usr/share/zoneinfo", v)
		if got := c.ZoneDatabase().Version; got != want {
			t.Errorf("WithZoneDatabase(%q): version %q, want %q", v, got, want)
		}
		got := New(start(), nil, WithZoneDB(ZoneDB{Present: true, Version: v})).ZoneDatabase().Version
		if got != want {
			t.Errorf("WithZoneDB(%q): version %q, want %q", v, got, want)
		}
	}
}

// O-F04-432 shape: after Ticker.Reset no tick of the old schedule is received, and the new
// period counts from the reset (mutant M55: Reset kept the old period).
func TestTickerResetDropsOldSchedule(t *testing.T) {
	c := New(start(), nil)
	tk := c.NewTicker(time.Second)
	c.Advance(time.Second) // a tick of the old schedule, unread
	tk.Reset(time.Minute)
	if v, ok := received(tk.C()); ok {
		t.Fatalf("a stale tick %v after Reset", v)
	}
	c.Advance(59 * time.Second)
	if v, ok := received(tk.C()); ok {
		t.Fatalf("a tick %v on the old period", v)
	}
	c.Advance(time.Second)
	if v, ok := received(tk.C()); !ok || !v.Equal(start().Add(61*time.Second)) {
		t.Fatalf("tick %v %v, want one at +61s", v, ok)
	}
	c.Advance(time.Second)
	if v, ok := received(tk.C()); ok {
		t.Fatalf("a tick %v one second later: the old period is kept", v)
	}
	c.Advance(59 * time.Second)
	if v, ok := received(tk.C()); !ok || !v.Equal(start().Add(121*time.Second)) {
		t.Fatalf("tick %v %v, want the next one at +121s", v, ok)
	}
}

// After Ticker.Stop no tick that was waiting is received.
func TestTickerStopDropsUnreadTick(t *testing.T) {
	c := New(start(), nil)
	tk := c.NewTicker(time.Second)
	c.Advance(time.Second)
	tk.Stop()
	if v, ok := received(tk.C()); ok {
		t.Fatalf("a tick %v after Stop", v)
	}
}

// A slow reader's ticker costs one step per Advance, not one per period: a 1 ms ticker over an
// hour fires once, keeps the first tick, and ticks next at the first period after the hour.
func TestTickerAdvanceSkipsDroppedTicks(t *testing.T) {
	c := New(start(), nil)
	tk := c.NewTicker(time.Millisecond)
	ft := tk.(*fakeTicker)
	fires := 0
	c.mu.Lock()
	inner := ft.e.fire
	ft.e.fire = func(w time.Time) { fires++; inner(w) }
	c.mu.Unlock()
	c.Advance(time.Hour)
	if fires != 1 {
		t.Fatalf("the ticker fired %d times for one unread tick", fires)
	}
	if v, ok := received(tk.C()); !ok || !v.Equal(start().Add(time.Millisecond)) {
		t.Fatalf("first tick %v %v", v, ok)
	}
	c.Advance(time.Millisecond)
	if v, ok := received(tk.C()); !ok || !v.Equal(start().Add(time.Hour+time.Millisecond)) {
		t.Fatalf("next tick %v %v, want +1h1ms", v, ok)
	}
}

// deadlineCtx is a parent with a real deadline, made without reading the real clock.
type deadlineCtx struct {
	context.Context
	at time.Time
}

func (d deadlineCtx) Deadline() (time.Time, bool) { return d.at, true }

// A fake context does not report its own deadline but keeps a real parent's (tier.RealDeadline),
// so a socket in the netns tier still gets the real bound.
func TestWithTimeoutKeepsParentDeadline(t *testing.T) {
	c := New(start(), nil)
	at := time.Date(2026, time.November, 12, 10, 0, 0, 0, time.UTC)
	ctx, cancel := c.WithTimeout(deadlineCtx{Context: context.Background(), at: at}, time.Second)
	defer cancel()
	if got, ok := ctx.Deadline(); !ok || !got.Equal(at) {
		t.Fatalf("deadline %v %v, want the parent's %v", got, ok, at)
	}
	dctx, dcancel := c.WithDeadline(context.Background(), c.Mono().Add(time.Second))
	defer dcancel()
	if _, ok := dctx.Deadline(); ok {
		t.Fatal("a fake deadline without a real parent is reported")
	}
}

// REQ-RM-1055, 5.1.2: Advance fires entries in due order, ties in creation order, each with the
// readings of its due time (a max-heap or a fire-at-target mutant fails here).
func TestAdvanceFiresEntriesInDueOrder(t *testing.T) {
	c := New(start(), nil)
	type rec struct {
		id      int
		elapsed time.Duration
		wall    time.Time
	}
	var log []rec
	dues := []time.Duration{3 * time.Second, time.Second, 2 * time.Second, time.Second}
	c.mu.Lock()
	for i, d := range dues {
		c.addLocked(&entry{fire: func(w time.Time) {
			log = append(log, rec{i, time.Duration(c.elapsed), w})
		}}, d)
	}
	c.mu.Unlock()
	c.Advance(5 * time.Second)
	want := []rec{{1, time.Second, start().Add(time.Second)}, {3, time.Second, start().Add(time.Second)},
		{2, 2 * time.Second, start().Add(2 * time.Second)}, {0, 3 * time.Second, start().Add(3 * time.Second)}}
	if len(log) != len(want) {
		t.Fatalf("fired %v", log)
	}
	for i := range want {
		if log[i].id != want[i].id || log[i].elapsed != want[i].elapsed || !log[i].wall.Equal(want[i].wall) {
			t.Fatalf("firing %d: %+v, want %+v (all: %+v)", i, log[i], want[i], log)
		}
	}
}
