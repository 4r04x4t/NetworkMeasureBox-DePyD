//go:build !router

package netdsvc

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netd/dhcpc"
	"nmb/internal/netd/dhcpd"
	"nmb/internal/netd/firewall"
	"nmb/internal/netd/lan"
	wanplan "nmb/internal/netd/wan"
	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/sockdiag"
	"nmb/platform/linux/tune"
)

// The box on a raw uplink: router mode with wan_proto dhcp leases the WAN address from the ISP's
// server through the verified guard, sets the default route, and a LAN client reaches the ISP
// side through NAT; the revert removes the lease's address and route. Then the same with a
// static plan.
func TestRouterOnRawUplinkDHCPInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) { rawUplink(t, b, wanplan.DHCP, wanplan.MAC{}) })
}

// wan_mac: the WAN link has the plan's address while router mode runs and its own one after.
func TestRouterWANMACInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) { rawUplink(t, b, wanplan.DHCP, wanplan.MAC{0x02, 0x4e, 0x4d, 0x42, 0x00, 0x07}) })
}

func TestRouterOnRawUplinkStaticInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) { rawUplink(t, b, wanplan.Static, wanplan.MAC{}) })
}

func rawUplink(t *testing.T, b *netns.Bed, proto string, mac wanplan.MAC) {
	a, isp, c := b.Node("a"), b.Node("isp"), b.Node("c")
	b.Cable(a, "v0", isp, "i0")
	b.Addr(isp, "i0", netip.PrefixFrom(wan(1), 24))
	b.Cable(a, "lan0", c, "c0")
	lanGW := reserved.IPv4(reserved.BlockISP, 1)
	b.Addr(a, "lan0", netip.PrefixFrom(lanGW, 24))
	b.Addr(c, "c0", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 2), 24))
	b.Route(c, netip.MustParsePrefix("0.0.0.0/0"), lanGW)
	ctx, stop := context.WithCancel(tier.RealDeadline(t, 60*time.Second))
	defer stop()
	if proto == wanplan.DHCP {
		ispServer(t, ctx, isp)
	}
	be, w, sys := boxKernel(t, a)
	defer func() { _ = be.Close(); _ = sys.Close() }()
	owner := ownerSession(t, a, c, lanGW)
	defer func() { _ = owner.Close() }()
	fw, fwdf := openFw(t, a)
	ctl := &firewall.Controller{Backend: fw, Forward: nsFwd{a, fwdf}, Conns: nsConns(a), Enforce: func() (bool, string) { return true, "on" }}
	clk := clock.New(time.Unix(1700000000, 0), time.UTC)
	k := &tee{Backend: be, Watcher: w, loop: make(chan struct{})}
	dir := t.TempDir()
	plan, open := wanOf(a, proto)
	if mac != (wanplan.MAC{}) {
		inner := plan
		plan = func() (wanplan.Config, error) { c, err := inner(); c.MAC = mac; return c, err }
	}
	own := linkMAC(t, ctx, be, "v0")
	mc := NewModeCtl(ctl, k, be, mode.FileStore{Path: dir + "/pending.json"}, dir+"/mode.json", func() int64 { return 1 }, nil).
		WithLAN(func() (lan.Config, error) { return lan.Config{Addr: netip.PrefixFrom(lanGW, 24)}, nil }).
		WithWAN(plan, be, open, nmbclock.New(nil, nil), func(code string) { t.Log(code) })
	l := &Loop{Kernel: k, Tuner: sys, Clock: clk, Memory: tune.MemoryLow, Firewall: ctl, Mode: mc}
	go func() { _ = w.Run(ctx) }()
	go l.Run(ctx)
	if r := mc.Call(ctx, ModeRequest{Op: OpModeSet, Mode: link.ModeRouter, LAN: "lan0", WAN: "v0", ChangeID: "t1", DeadlineS: 60}); !r.Applied {
		t.Fatalf("set: %+v (firewall %+v)", r, l.Status().Firewall)
	}
	got := routed(t, ctx, l, be, isp, c, proto)
	if mac != (wanplan.MAC{}) && linkMAC(t, ctx, be, "v0") != [6]byte(mac) {
		t.Fatalf("WAN address %x, want the plan's", linkMAC(t, ctx, be, "v0"))
	}
	clk.Advance(61 * time.Second)
	waitMode(t, ctx, l, link.ModeStandalone)
	if linkMAC(t, ctx, be, "v0") != own {
		t.Fatalf("WAN address %x after the revert, want its own %x", linkMAC(t, ctx, be, "v0"), own)
	}
	if hasAddr(t, ctx, be, got) || defaultVia(t, ctx, be, wan(1)) || l.Status().WAN != nil {
		t.Fatalf("the WAN stayed after the revert: %+v", l.Status().WAN)
	}
}

// routed: the WAN has its address and the default route, and the LAN client reaches the ISP
// side from the box's WAN address (NAT); the address is returned for the revert's check.
func routed(t *testing.T, ctx context.Context, l *Loop, be *rtnl.Backend, isp, c *netns.Node, proto string) netip.Prefix {
	got := waitWAN(t, ctx, l, proto)
	if !hasAddr(t, ctx, be, got) || !defaultVia(t, ctx, be, wan(1)) {
		t.Fatalf("no address %v or default route", got)
	}
	if seen := reach(t, isp, c, wan(1)); seen != got.Addr() {
		t.Fatalf("the ISP saw %v, want the box's WAN address %v (NAT)", seen, got.Addr())
	}
	return got
}

// wanOf is the WAN plan of the test and the DHCP socket opened in the box's node.
func wanOf(a *netns.Node, proto string) (func() (wanplan.Config, error), OpenDHCP) {
	plan := func() (wanplan.Config, error) {
		if proto == wanplan.Static {
			return wanplan.Config{Proto: wanplan.Static, Addr: netip.PrefixFrom(wan(7), 24), Gateway: wan(1)}, nil
		}
		return wanplan.Config{Proto: wanplan.DHCP}, nil
	}
	open := func(l string) (conn dhcpc.Conn, err error) {
		err = a.Do(func() (e error) { conn, e = dhcpc.Open(l); return e })
		return conn, err
	}
	return plan, open
}

// nsConns reads the established connections in the box's node.
func nsConns(a *netns.Node) func(context.Context, []uint16) ([]sockdiag.Conn, error) {
	return func(ctx context.Context, p []uint16) (out []sockdiag.Conn, err error) {
		err = a.Do(func() (e error) { out, e = sockdiag.Established(ctx, p); return e })
		return out, err
	}
}

// ispServer is the ISP's DHCP server on i0 (dhcpd, the box's own server code, as a stand-in).
func ispServer(t *testing.T, ctx context.Context, isp *netns.Node) {
	srv := &dhcpd.Service{Link: "i0", MAC: [6]byte{2, 0, 0, 0, 0, 0x11}, Clock: nmbclock.New(nil, nil),
		Plan: dhcpd.Plan{Addr: netip.PrefixFrom(wan(1), 24), Start: wan(100), End: wan(110), Lease: time.Hour}}
	srv.Listen = func() (u *net.UDPConn, err error) {
		err = isp.Do(func() (e error) { u, e = dhcpd.Listen("i0", 67); return e })
		return u, err
	}
	srv.Probe = func(context.Context) ([]netip.Addr, error) { return nil, nil }
	go srv.Run(ctx)
	t.Cleanup(func() { t.Logf("server %+v", srv.Status()) })
}

// boxKernel opens rtnetlink, its watcher and the sysctls in the box's node.
func boxKernel(t *testing.T, a *netns.Node) (be *rtnl.Backend, w *rtnl.Watcher, sys *tune.Sysctl) {
	if err := a.Do(func() (err error) {
		if be, err = rtnl.Open(); err != nil {
			return err
		}
		if w, err = rtnl.NewWatcher(be); err != nil {
			return err
		}
		sys, err = tune.Open(tune.ProcSys)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return be, w, sys
}

// waitWAN waits for the WAN's address: a bound lease, or the static plan.
func waitWAN(t *testing.T, ctx context.Context, l *Loop, proto string) netip.Prefix {
	t.Helper()
	for {
		st := l.Status().WAN
		switch {
		case st != nil && proto == wanplan.Static && st.State == "static":
			return netip.PrefixFrom(wan(7), 24)
		case st != nil && st.DHCP != nil && st.DHCP.State == "bound" && st.DHCP.Lease != nil:
			return st.DHCP.Lease.Addr
		}
		select {
		case <-ctx.Done():
			t.Fatalf("no WAN address: %+v", l.Status().WAN)
		case <-time.After(50 * time.Millisecond):
			l.modeStatus()
		}
	}
}

func defaultVia(t *testing.T, ctx context.Context, be *rtnl.Backend, gw netip.Addr) bool {
	t.Helper()
	rs, err := be.Routes(ctx, 2, rtnl.TableMain)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.Default() && r.Gateway == gw && r.Owned() {
			return true
		}
	}
	return false
}

// reach connects from c to a listener at to in isp and gives the address isp saw.
func reach(t *testing.T, isp, c *netns.Node, to netip.Addr) netip.Addr {
	t.Helper()
	var ln net.Listener
	if err := isp.Do(func() (err error) { ln, err = net.Listen("tcp", netip.AddrPortFrom(to, 8080).String()); return err }); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	seen := make(chan netip.Addr, 1)
	go func() {
		x, err := ln.Accept()
		if err != nil {
			seen <- netip.Addr{}
			return
		}
		seen <- netip.MustParseAddrPort(x.RemoteAddr().String()).Addr()
		_ = x.Close()
	}()
	var s net.Conn
	if err := c.Do(func() (err error) {
		s, err = net.DialTimeout("tcp", netip.AddrPortFrom(to, 8080).String(), 5*time.Second)
		return err
	}); err != nil {
		t.Fatalf("the LAN client cannot reach the ISP side: %v", err)
	}
	_ = s.Close()
	return <-seen
}

func linkMAC(t *testing.T, ctx context.Context, be *rtnl.Backend, name string) [6]byte {
	t.Helper()
	l, err := be.LinkByName(ctx, name)
	if err != nil || len(l.MAC) != 6 {
		t.Fatalf("link %s: %v", name, err)
	}
	return [6]byte(l.MAC)
}
