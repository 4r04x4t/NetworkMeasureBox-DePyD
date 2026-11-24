package engine

import (
	"net/netip"
	"testing"
	"time"

	"nmb/internal/probe/echo"
	"nmb/internal/probe/minute"
	"nmb/internal/probe/sock"
	fakeclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// M-01 round 2 (device test 6, the TP-Link without a WAN route), netns tier: the engine on the
// real datagram ICMP socket of a node that has no route at all. Every send fails with
// ENETUNREACH; the finished minute has every request lost, every loss unsendable (nothing left
// the box), and the reading has the errno code.
func TestNoRouteIsUnsendable(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(b *netns.Bed) {
		clk := fakeclock.New(start, time.UTC)
		var out []minute.Summary
		open := func(f echo.Family) (Conn, error) {
			var s *sock.Socket
			err := b.Main().Do(func() (err error) { s, err = sock.Open(f, 16<<10, 16, clk); return err })
			return s, err
		}
		e, err := New(Config{Targets: []netip.Addr{netip.MustParseAddr("203.0.113.1")}, Interval: interval}, Deps{Clock: clk,
			Open: open, Random: func([]byte) error { return nil }, Emit: func(s minute.Summary) { out = append(out, s) }})
		if err != nil {
			t.Fatal(err)
		}
		e.start()
		defer e.closeAll()
		for end := clk.Mono().Add(time.Minute + 2*time.Second); clk.Mono().Before(end); {
			clk.Advance(e.untilWake())
			e.onTimer()
		}
		snap := e.Stats().Snapshot()
		if len(out) != 1 || out[0].Sent != 120 || out[0].Lost != 120 || out[0].LostUnsendable != 120 || snap.SendError != "enetunreach" {
			t.Fatalf("minutes %+v, reading %+v", out, snap)
		}
	})
}
