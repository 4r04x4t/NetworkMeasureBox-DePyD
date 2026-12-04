//go:build !router

package dhcpc

import (
	"context"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netd/dhcpd"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// On a real kernel, the UDP socket on a link without an address sends a broadcast DISCOVER that
// a server on the far end receives (no raw socket needed).
func TestBroadcastFromNoAddressInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, isp := b.Node("box"), b.Node("isp")
		b.Cable(box, "wan0", isp, "i0")
		b.Addr(isp, "i0", netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, 1), 24))
		var srv *net.UDPConn
		if err := isp.Do(func() (e error) { srv, e = dhcpd.Listen("i0", 67); return e }); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = srv.Close() }()
		var u *UDP
		if err := box.Do(func() (e error) { u, e = Open("wan0"); return e }); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = u.Close() }()
		_ = box.Do(func() error { return os.WriteFile("/proc/sys/net/ipv4/conf/wan0/rp_filter", []byte("1"), 0o600) })
		if err := u.Send(ask{typ: discover, xid: 1, mac: mac, bcast: true}.build(), netip.MustParseAddr("255.255.255.255")); err != nil {
			t.Fatal("send:", err)
		}
		_ = srv.SetReadDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, 1500)
		n, from, err := srv.ReadFromUDPAddrPort(buf)
		if err != nil {
			t.Fatal("not received:", err)
		}
		m, err := dhcpd.Parse(buf[:n])
		if err != nil || m.Type != dhcpd.Discover || from.Port() != 68 {
			t.Fatalf("%v %v %v", m, err, from)
		}
		// The answer is broadcast from an address the box has no route to: the packet socket
		// still gets it.
		off := dhcpd.Build(dhcpd.Reply{Type: dhcpd.Offer, To: m, Server: reserved.IPv4(reserved.BlockBoxWAN, 1),
			YIAddr: reserved.IPv4(reserved.BlockBoxWAN, 9), Lease: time.Hour})
		if _, err := srv.WriteToUDPAddrPort(off, netip.MustParseAddrPort("255.255.255.255:68")); err != nil {
			t.Fatal(err)
		}
		got := make(chan []byte, 1)
		go func() { b, _ := u.Recv(); got <- b }()
		select {
		case b := <-got:
			if a, err := parse(b); err != nil || a.typ != offer || a.xid != 1 {
				t.Fatalf("%+v %v", a, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the offer did not arrive")
		}
	})
}

// On a real kernel, the ARP probe finds an address the far end holds and passes a free one.
func TestARPProbeInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, isp := b.Node("box"), b.Node("isp")
		b.Cable(box, "wan0", isp, "i0")
		taken := reserved.IPv4(reserved.BlockBoxWAN, 1)
		b.Addr(isp, "i0", netip.PrefixFrom(taken, 24))
		for addr, want := range map[netip.Addr]bool{taken: true, reserved.IPv4(reserved.BlockBoxWAN, 9): false} {
			if used, err := probeOn(box, addr); err != nil || used != want {
				t.Fatalf("%v: used %v, %v", addr, used, err)
			}
		}
	})
}

// probeOn runs the ARP probe on n's wan0.
func probeOn(n *netns.Node, addr netip.Addr) (used bool, err error) {
	err = n.Do(func() (e error) {
		ifi, e := net.InterfaceByName("wan0")
		if e != nil {
			return e
		}
		used, e = ARPProber("wan0", [6]byte(ifi.HardwareAddr), nmbclock.New(nil, nil))(context.Background(), addr)
		return e
	})
	return used, err
}

// OPENS-1 item 1: on a real kernel, a WAN port without any IPv4 address (rp_filter on) hears a
// router's OFFER through the packet-socket probe; the box's own server (self) is not a router.
func TestOfferProbeBarePortInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, rt := b.Node("box"), b.Node("rt")
		b.Cable(box, "wan0", rt, "r0")
		routerAddr := reserved.IPv4(reserved.BlockBoxWAN, 1)
		b.Addr(rt, "r0", netip.PrefixFrom(routerAddr, 24))
		_ = box.Do(func() error { return os.WriteFile("/proc/sys/net/ipv4/conf/all/rp_filter", []byte("1"), 0o600) })
		_ = box.Do(func() error { return os.WriteFile("/proc/sys/net/ipv4/conf/wan0/rp_filter", []byte("1"), 0o600) })
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 60*time.Second))
		defer stop()
		real := nmbclock.New(nil, nil)
		srv := &dhcpd.Service{Link: "r0", MAC: [6]byte{2, 0, 0, 0, 0, 0x99}, Clock: real,
			Plan: dhcpd.Plan{Addr: netip.PrefixFrom(routerAddr, 24), Start: reserved.IPv4(reserved.BlockBoxWAN, 10), End: reserved.IPv4(reserved.BlockBoxWAN, 20), Lease: time.Hour}}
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
		probe := func(self netip.Addr) (bool, error) { return offerOn(ctx, box, self, real) }
		if got, err := probe(netip.Addr{}); err != nil || !got {
			t.Fatalf("the router was not heard on the bare port: %v %v", got, err)
		}
		if got, err := probe(routerAddr); err != nil || got {
			t.Fatalf("the box's own server counted as a router: %v %v", got, err)
		}
		if n := srv.Status().Leases; n != 0 {
			t.Fatalf("the probe took a lease: %d", n)
		}
	})
}

// offerOn runs the packet-socket offer probe on n's wan0.
func offerOn(ctx context.Context, n *netns.Node, self netip.Addr, clk nmbclock.Clock) (got bool, err error) {
	err = n.Do(func() error {
		ifi, e := net.InterfaceByName("wan0")
		if e != nil {
			return e
		}
		got, e = OfferProbe(ctx, "wan0", [6]byte(ifi.HardwareAddr), self, clk)
		return e
	})
	return got, err
}
