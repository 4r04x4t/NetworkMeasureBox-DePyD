//go:build !router

package svc

import (
	"context"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/internal/wg/wgkey"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/wgnl"
)

// T-NS-TUNNEL (this slice's part) and T-REVOKE in a bed: the box runs the real service on a
// kernel WireGuard link; the phone node is configured from the issued profile by the test's own
// reader; the phone pings the box's tunnel address; delete stops the tunnel at once; stop
// removes the link.
func TestTunnelInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		b.NeedKind("wireguard")
		box, ph := b.Node("box"), b.Node("phone")
		b.Cable(box, "wan0", ph, "p0")
		boxIP := reserved.IPv4(reserved.BlockBoxWAN, 2)
		b.Addr(box, "wan0", netip.PrefixFrom(boxIP, 24))
		b.Addr(ph, "p0", netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, 50), 24))
		s := &Service{Clock: nmbclock.New(nil, nil), Store: Store{Dir: t.TempDir()}, Synced: func() bool { return true }}
		closeK := openIn(t, box, s)
		defer closeK()
		ctx := context.Background()
		if rep := s.Call(ctx, Request{Verb: "start"}); !rep.OK {
			t.Fatalf("start: %s", rep.Code)
		}
		rep := s.Call(ctx, Request{Verb: "peer.add", Name: "phone", Endpoint: boxIP.String()})
		if !rep.OK || rep.Applied == nil || !*rep.Applied {
			t.Fatalf("add: %+v", rep)
		}
		var is Issued
		if err := json.Unmarshal(rep.Issued, &is); err != nil {
			t.Fatal(err)
		}
		closeP := phoneFrom(t, ph, readProfile(t, is.Profile))
		defer closeP()
		if n := ping(ph, 3); n == 0 {
			t.Fatal("no answer through the tunnel")
		}
		checkOnline(t, s)
		if rep := s.Call(ctx, Request{Verb: "peer.delete", Name: "phone"}); !rep.OK || !*rep.Applied {
			t.Fatalf("delete: %+v", rep)
		}
		if n := ping(ph, 2); n != 0 {
			t.Fatalf("%d answers after the peer was revoked", n)
		}
		if rep := s.Call(ctx, Request{Verb: "stop"}); !rep.OK {
			t.Fatalf("stop: %s", rep.Code)
		}
		for _, l := range box.Links() {
			if l.Name == LinkName {
				t.Fatal("link left after stop")
			}
		}
	})
}

func ping(n *netns.Node, count int) int {
	ctx, cancel := nmbclock.New(nil, nil).WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, _ := n.Ping(ctx, DefaultSubnet4.Addr(), count)
	return got
}

func checkOnline(t *testing.T, s *Service) {
	t.Helper()
	st := s.Status(context.Background())
	if st.State != "running" || len(st.Peers) != 1 {
		t.Fatalf("status %+v", st)
	}
	p := st.Peers[0]
	if p.Online == nil || !*p.Online || p.Rx == nil || *p.Rx == 0 || p.Endpoint == nil || st.Online == nil || *st.Online != 1 {
		t.Fatalf("peer %+v", p)
	}
}

// openIn opens the service's kernel sockets inside node n (a socket keeps its namespace).
func openIn(t *testing.T, n *netns.Node, s *Service) func() {
	t.Helper()
	var closeK func()
	_ = n.Do(func() error { closeK = s.openKernel(context.Background()); return nil })
	if s.Kernel == nil {
		t.Fatalf("no kernel: %s", s.Reason)
	}
	return closeK
}

// profileFields is what the test's reader takes from a profile (independent of the writer).
type profileFields struct {
	priv, server, psk wgkey.Key
	addr              netip.Addr
	endpoint          netip.AddrPort
}

func readProfile(t *testing.T, text string) profileFields {
	t.Helper()
	kv := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(line, " = "); ok {
			kv[k] = v
		}
	}
	var f profileFields
	var err error
	f.priv, err = wgkey.Parse(kv["PrivateKey"])
	f.server, _ = wgkey.Parse(kv["PublicKey"])
	f.psk, _ = wgkey.Parse(kv["PresharedKey"])
	v4, _, _ := strings.Cut(kv["Address"], "/")
	f.addr, _ = netip.ParseAddr(v4)
	f.endpoint, _ = netip.ParseAddrPort(kv["Endpoint"])
	if err != nil || f.server.IsZero() || f.psk.IsZero() || !f.addr.IsValid() || !f.endpoint.IsValid() || kv["AllowedIPs"] != "0.0.0.0/0, ::/0" {
		t.Fatalf("profile not readable: %v\n%s", err, text)
	}
	return f
}

// phoneFrom makes the phone's WireGuard link from the profile fields.
func phoneFrom(t *testing.T, n *netns.Node, f profileFields) func() {
	t.Helper()
	var rt *rtnl.Backend
	var wg *wgnl.Backend
	err := n.Do(func() (e error) {
		if rt, e = rtnl.Open(); e != nil {
			return e
		}
		wg, e = wgnl.Open(context.Background())
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(rt.LinkCreate(ctx, "wireguard", "wgph", "nmb:test-phone"))
	l, err := rt.LinkByName(ctx, "wgph")
	must(err)
	ka := uint16(25)
	must(wg.Configure(ctx, l.Index, wgnl.Config{PrivateKey: &f.priv, Peers: []wgnl.PeerConfig{{PublicKey: f.server, PSK: &f.psk,
		Endpoint: f.endpoint, Keepalive: &ka, AllowedIPs: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}}}}))
	must(rt.AddrAdd(ctx, l.Index, netip.PrefixFrom(f.addr, 32)))
	must(rt.LinkSetUp(ctx, l.Index, true))
	must(rt.RouteAdd(ctx, rtnl.Route{Dst: DefaultSubnet4.Masked(), Link: l.Index}))
	return func() { _ = wg.Close(); _ = rt.Close() }
}

// N13-R6 on the real kernel: a PPPoE-sized uplink gives 1412; a new uplink MTU is followed.
func TestMTUInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		b.NeedKind("wireguard")
		box, isp := b.Node("box"), b.Node("isp")
		b.Cable(box, "wan0", isp, "i0")
		b.Addr(box, "wan0", netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, 2), 24))
		b.Route(box, netip.MustParsePrefix("0.0.0.0/0"), reserved.IPv4(reserved.BlockBoxWAN, 1))
		s := &Service{Clock: nmbclock.New(nil, nil), Store: Store{Dir: t.TempDir()}, Synced: func() bool { return true }}
		defer openIn(t, box, s)()
		ctx := context.Background()
		rt := s.Kernel.(*System).RT
		wan, err := rt.LinkByName(ctx, "wan0")
		if err != nil {
			t.Fatal(err)
		}
		mtuOf := func() uint32 {
			l, err := rt.LinkByName(ctx, LinkName)
			if err != nil {
				t.Fatal(err)
			}
			return l.MTU
		}
		if err := rt.LinkSetMTU(ctx, wan.Index, 1492); err != nil {
			t.Fatal(err)
		}
		if rep := s.Call(ctx, Request{Verb: "start"}); !rep.OK {
			t.Fatalf("start: %s", rep.Code)
		}
		if got := mtuOf(); got != 1412 {
			t.Fatalf("mtu %d at the start", got)
		}
		if err := rt.LinkSetMTU(ctx, wan.Index, 1500); err != nil {
			t.Fatal(err)
		}
		if err := s.Store.SaveSettings(Settings{Enabled: true, Port: DefaultPort, Subnet4: DefaultSubnet4, Subnet6: DefaultSubnet6, DNS: DefaultDNS}); err != nil {
			t.Fatal(err)
		}
		s.Reconcile(ctx)
		if got := mtuOf(); got != 1420 {
			t.Fatalf("mtu %d after the uplink changed", got)
		}
		_ = s.Call(ctx, Request{Verb: "stop"})
	})
}
