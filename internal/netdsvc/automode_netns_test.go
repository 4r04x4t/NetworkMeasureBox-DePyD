//go:build !router

package netdsvc

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netd/automode"
	"nmb/internal/netd/dhcpd"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/netd/link"
)

// MODE-AUTO on a real kernel: the box's WAN port (v0) is cabled to a router node (r0). Auto
// mode with nobody answering builds router mode after 90 s (fake clock); a real DHCP server
// starting on the router node is found by the real probe, and the box leaves router mode at once:
// its own LAN DHCP server stops, so it never serves beside another server.
func TestAutoModeInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(nb *netns.Bed) {
		box, rt := nb.Node("box"), nb.Node("rt")
		nb.Cable(box, "v0", rt, "r0")
		routerAddr := reserved.IPv4(reserved.BlockISP, 200) // not the box's own LAN address (198.51.100.1), which the probe ignores
		nb.Addr(rt, "r0", netip.PrefixFrom(routerAddr, 24))
		nb.Addr(box, "v0", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 50), 24)) // router mode's WAN address (a modem's lease)
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 60*time.Second))
		defer stop()
		real := nmbclock.New(nil, nil) // socket deadlines are wall times
		var mac [6]byte
		copy(mac[:], box.Link("v0").MAC)

		b, _ := autoBed(t, map[string]string{"mode": "auto", "wan_interface": "eth1"})
		b.ctl.auto.probe.Offer = func(ctx context.Context, _ string, _ [6]byte, self netip.Addr) (got bool, err error) {
			err = box.Do(func() error {
				ids, e := dhcpd.Probe(ctx, "v0", mac, self, real)
				got = len(ids) > 0
				return e
			})
			return got, err
		}
		b.observe(t)
		b.clk.Advance(automode.RouterMissing)
		if v := b.observe(t); b.ctl.sw.Active() != link.ModeRouter {
			t.Fatalf("no router mode with nobody answering: %+v", v)
		}
		checkDHCPStarted(t, b)

		srv := &dhcpd.Service{Link: "r0", MAC: [6]byte{2, 0, 0, 0, 0, 0x99}, Clock: real,
			Plan: dhcpd.Plan{Addr: netip.PrefixFrom(routerAddr, 24), Start: reserved.IPv4(reserved.BlockISP, 210), End: reserved.IPv4(reserved.BlockISP, 220), Lease: time.Hour}}
		srv.Listen = func() (c *net.UDPConn, err error) {
			err = rt.Do(func() (e error) { c, e = dhcpd.Listen("r0", 67); return e })
			return c, err
		}
		srv.Probe = func(context.Context) ([]netip.Addr, error) { return nil, nil }
		go srv.Run(ctx)
		for srv.Status().State != dhcpd.StateServing {
			if ctx.Err() != nil {
				t.Fatalf("router's server: %+v", srv.Status())
			}
			time.Sleep(50 * time.Millisecond)
		}
		b.clk.Advance(automode.ProbeEvery)
		if v := b.observe(t); v.Reason != automode.ReasonOffer || b.ctl.sw.Active() != link.ModeStandalone {
			t.Fatalf("a real DHCP server did not end router mode: %+v %s", v, b.ctl.sw.Active())
		}
		if !b.dhcp.stopped || b.ctl.ap.dhcpStatus() != nil {
			t.Fatal("the box's DHCP server kept serving beside the router's")
		}
	})
}
