package engine

import (
	"errors"
	"net/netip"
	"testing"
	"time"

	"nmb/internal/probe/echo"
	"nmb/internal/probe/minute"
	fakeclock "nmb/internal/testbed/clock"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
)

// The test bed of the engine: a FakeClock, the ICMP fake as the IPv4 socket, and a driver that
// does what Run's select does, in one goroutine: it moves the clock to the next thing that is
// due (a reply of the fake, the engine's wake, the end), delivers due replies, and runs the
// engine's timer work when its wake is reached. So every run is the same.

// start is a wall time on a minute boundary: 2025-11-11T12:00:00Z.
var start = time.Date(2025, 11, 11, 12, 0, 0, 0, time.UTC)

// Documentation addresses (RFC 5737) as targets.
var (
	targetA = netip.MustParseAddr("192.0.2.1")
	targetB = netip.MustParseAddr("198.51.100.7")
)

type bed struct {
	t     testing.TB
	clk   *fakeclock.FakeClock
	r     *fakeicmp.Responder
	e     *Engine
	out   []minute.Summary
	opens int
	// openErr, when set, is what Open returns.
	openErr error
}

func newBed(t testing.TB, targets []netip.Addr, interval time.Duration, script fakeicmp.Script) *bed {
	t.Helper()
	b := &bed{t: t, clk: fakeclock.New(start, time.UTC)}
	b.r = fakeicmp.New(b.clk, echo.V4, 4096, script)
	e, err := New(Config{Targets: targets, Interval: interval}, Deps{Clock: b.clk, Open: b.open,
		Random: func(p []byte) error { copy(p, "nmbnonce"); return nil }, Emit: func(s minute.Summary) { b.out = append(b.out, s) }})
	if err != nil {
		t.Fatal(err)
	}
	b.e = e
	e.start()
	return b
}

func (b *bed) open(f echo.Family) (Conn, error) {
	b.opens++
	if b.openErr != nil {
		return nil, b.openErr
	}
	if f != echo.V4 {
		return nil, errors.New("no IPv6 in this bed")
	}
	return b.r, nil
}

// run drives the engine for d of fake time.
func (b *bed) run(d time.Duration) {
	end := b.clk.Mono().Add(d)
	wakeAt := b.clk.Mono().Add(b.e.untilWake())
	for {
		now := b.clk.Mono()
		next := end
		if wakeAt.Before(next) {
			next = wakeAt
		}
		if due, ok := b.r.NextDue(); ok && due.Before(next) {
			next = due
		}
		if next.After(now) {
			b.clk.Advance(next.Sub(now))
		}
		b.deliver()
		if !b.clk.Mono().Before(wakeAt) {
			b.e.onTimer()
		}
		wakeAt = b.clk.Mono().Add(b.e.untilWake())
		if !b.clk.Mono().Before(end) {
			return
		}
	}
}

func (b *bed) deliver() {
	b.r.Deliver()
	f := &b.e.fams[0]
	for f.packets != nil {
		select {
		case p, ok := <-f.packets:
			b.e.onPacket(f, p, ok)
		default:
			return
		}
	}
}

// minutesOf are the summaries of target i, in order.
func (b *bed) minutesOf(i int) []minute.Summary {
	var out []minute.Summary
	for _, s := range b.out {
		if s.Target == i {
			out = append(out, s)
		}
	}
	return out
}

// always answers every request after d.
func always(d time.Duration) fakeicmp.Script {
	return func(int, netip.Addr) fakeicmp.Behaviour { return fakeicmp.Behaviour{Delay: d} }
}
