//go:build linux && !router

package pppoe

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"nmb/internal/testbed/tier"

	nmbclock "nmb/internal/clock"
	"nmb/platform/linux/rtnl"
)

// The kernel session's root harness (tools/pppoe-harness.sh): two network namespaces joined by
// a veth pair, the fake concentrator in one (TestHarnessAC, as root) and the box's side in the
// other under nmb-netd's own unit sandbox (TestHarnessBox, systemd-run as the nmb-netd user).
// Both are skipped unless NMB_PPPOE_HARNESS names them.

const (
	harnessEnv = "NMB_PPPOE_HARNESS"
	harnessMsg = "nmb-ppp-data"
)

func harness(t *testing.T, side string) {
	t.Helper()
	if v := tier.Require(t, harnessEnv); v != side {
		t.Fatalf("%s=%q, want %q", harnessEnv, v, side)
	}
}

// The concentrator: answers discovery and the session on ac0, and sends every IPv4 packet back
// swapped; passes once the box's datagram came.
func TestHarnessAC(t *testing.T) {
	tier.Need(t, tier.Harness)
	harness(t, "ac")
	d, err := OpenDisc("ac0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	ac := newAC(protoCHAP)
	ac.echoData = true
	s, err := openRawHere("ac0", ac.sid)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ac.toDisc = func(dst [6]byte, b []byte) { s.peer = dst; _ = d.Send(dst, b) }
	ac.toPPP = func(p uint16, b []byte) { _ = s.Send(p, b) }
	ctx, stop := context.WithTimeout(context.Background(), 90*time.Second)
	defer stop()
	go func() {
		for ctx.Err() == nil {
			if b, src, err := d.Recv(); err == nil {
				ac.onDisc(b, src)
			}
		}
	}()
	for ctx.Err() == nil {
		if b, err := s.Recv(); err == nil && len(b) >= 2 {
			ac.onPPP(uint16(b[0])<<8|uint16(b[1]), b[2:])
		}
		ac.mu.Lock()
		got := len(ac.data) > 0
		ac.mu.Unlock()
		if got {
			time.Sleep(2 * time.Second) // the box reads the answer and ends its session
			t.Logf("events %v", ac.seen())
			return
		}
	}
	t.Fatalf("no IPv4 packet over the session: %v", ac.seen())
}

// The box: discovery on box0, the kernel's session (AF_PPPOX, /dev/ppp), negotiation, the link
// set as nmb-netd sets it (MTU, up, address /32, default route through it), then a datagram to
// the peer and its answer back over nmbppp0.
func TestHarnessBox(t *testing.T) {
	tier.Need(t, tier.Harness)
	harness(t, "box")
	ctx, stop := context.WithTimeout(context.Background(), 60*time.Second)
	defer stop()
	clk := nmbclock.New(nil, nil)
	d, err := OpenDisc("box0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	p, err := discover(ctx, d, clk, "")
	if err != nil {
		t.Fatal(err)
	}
	defer padt(d, p)
	k, err := OpenKernel("box0", p, maxMRU)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	up, err := newLink(k, clk, "user@isp", []byte("secret")).negotiate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("up on %s: local %v peer %v dns %v mru %d", k.Name(), up.Local, up.Peer, up.DNS, up.MRU)
	setLink(t, ctx, k, up)
	roundTrip(t, up)
}

func setLink(t *testing.T, ctx context.Context, k *Kernel, up Up) {
	be, err := rtnl.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = be.Close() }()
	idx, err := k.Index()
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		be.LinkSetMTU(ctx, idx, uint32(up.MRU)), // #nosec G115 -- 576..1492
		be.LinkSetUp(ctx, idx, true),
		be.AddrLease(ctx, idx, netip.PrefixFrom(up.Local, 32), 0xffffffff, 0xffffffff),
		be.RouteReplace(ctx, rtnl.Route{Dst: netip.MustParsePrefix("0.0.0.0/0"), Link: idx, Table: rtnl.TableMain}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func roundTrip(t *testing.T, up Up) {
	c, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(up.Peer, 9)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte(harnessMsg)); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 64)
	n, from, err := c.ReadFromUDPAddrPort(buf)
	if err != nil || string(buf[:n]) != harnessMsg || from.Addr() != up.Peer {
		t.Fatalf("no answer over the session: %q %v %v", buf[:n], from, err)
	}
	t.Logf("datagram out and back over the kernel session")
}

// openRawHere is openRaw in the process's own namespace.
func openRawHere(link string, sid uint16) (*rawSes, error) {
	r, err := openRawIn(link)
	if r != nil {
		r.sid = sid
	}
	return r, err
}
