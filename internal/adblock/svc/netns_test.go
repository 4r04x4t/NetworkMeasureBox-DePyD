//go:build !router

package svc

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"

	"nmb/internal/adblock/match"
	"nmb/internal/adblock/serve"
	"nmb/internal/adblock/upstream"
	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// T-N12-01 and T-N12-25 (this slice): with the LAN published, a LAN client gets blocked and
// forwarded answers over UDP and TCP; the WAN side gets nothing; without the file nothing listens.
func TestServeInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, isp := b.Node("box"), b.Node("cl"), b.Node("isp")
		lanIP, wanIP, ispIP := topology(b, box, cl, isp)
		stopFake := resolverIn(t, isp, ispIP)
		defer stopFake()
		s := bedService(t, box, ispIP)
		s.Resolver = func() []netip.Addr { return []netip.Addr{ispIP} } // the line's resolver, chosen again when the file changes
		s.h.Policy.Store(&serve.Policy{Blocking: true, Rules: &match.Rules{List: match.Build([]string{"ads.example.com"})}})
		ctx, cancel := context.WithCancel(context.Background())
		defer func() { cancel(); s.ls.close(); s.closeSegs() }()
		follow := func() { _ = box.Do(func() error { s.followLAN(ctx); return nil }) }
		follow()
		if l, _ := s.ls.where(); l.Link != "" {
			t.Fatal("listening without a published LAN")
		}
		publishLAN(t, s, lanIP)
		follow()
		lan := netip.AddrPortFrom(lanIP, 53)
		expectFiltered(t, "lan", cl, lan)
		if a := askIn(t, isp, netip.AddrPortFrom(wanIP, 53), "www.example.com.", false); a != nil {
			t.Fatal("answered on the WAN")
		}
		// the access point's segment: listed in segments, served on its own link and address
		apIP, apc := segment(b, box)
		publishLAN(t, s, lanIP, Segment{Link: "ap0", Addr: netip.PrefixFrom(apIP, 24).String()})
		follow()
		ap := netip.AddrPortFrom(apIP, 53)
		expectFiltered(t, "ap", apc, ap)
		if a := askIn(t, cl, lan, "www.example.com.", false); a == nil {
			t.Fatal("the LAN stopped answering with the segment")
		}
		publishLAN(t, s, lanIP)
		follow()
		if a := askIn(t, apc, ap, "www.example.com.", false); a != nil {
			t.Fatal("still answering on the segment after it left the file")
		}
		_ = os.Remove(s.LANPath)
		follow()
		if a := askIn(t, cl, lan, "www.example.com.", false); a != nil {
			t.Fatal("still answering after the LAN went away")
		}
	})
}

// Answers of the fake resolver and the block list.
const (
	blockedA   = "0.0.0.0"
	forwardedA = "192.0.2.7"
)

// expectFiltered: over UDP and TCP the client node n gets the blocked name sinkholed and the
// other name forwarded from the server at to.
func expectFiltered(t *testing.T, where string, n *netns.Node, to netip.AddrPort) {
	t.Helper()
	for _, tcp := range []bool{false, true} {
		if a := askIn(t, n, to, "ads.example.com.", tcp); a == nil || a.Answer[0].(*dns.A).A.String() != blockedA {
			t.Fatalf("%s tcp %v: not blocked: %v", where, tcp, a)
		}
		if a := askIn(t, n, to, "www.example.com.", tcp); a == nil || a.Answer[0].(*dns.A).A.String() != forwardedA {
			t.Fatalf("%s tcp %v: not forwarded: %v", where, tcp, a)
		}
	}
}

// bedService is a service whose upstream pool exchanges from the box node with the ISP resolver.
func bedService(t *testing.T, box *netns.Node, ispIP netip.Addr) *Service {
	dir := t.TempDir()
	s := New(nmbclock.New(nil, nil), Store{Dir: dir})
	s.LANPath = filepath.Join(dir, "lan.json")
	s.pool.Exchange = func(ctx context.Context, to netip.AddrPort, q upstream.Question, dl func(time.Duration) time.Time) (a *dns.Msg, err error) {
		err = box.Do(func() (e error) { a, e = upstream.Exchange(ctx, to, q, dl); return e })
		return a, err
	}
	s.pool.Set([]netip.AddrPort{netip.AddrPortFrom(ispIP, 53)}, nil)
	return s
}

// publishLAN writes the LAN file netd publishes: the LAN on lan0 and the given segments.
func publishLAN(t *testing.T, s *Service, lanIP netip.Addr, segs ...Segment) {
	t.Helper()
	raw, _ := json.Marshal(LAN{Link: "lan0", Addr: netip.PrefixFrom(lanIP, 24).String(), Segments: segs})
	if err := os.WriteFile(s.LANPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// topology: box lan0 to the client, box wan0 to the ISP node; it gives the box's LAN and WAN
// addresses and the ISP's.
func topology(b *netns.Bed, box, cl, isp *netns.Node) (lanIP, wanIP, ispIP netip.Addr) {
	b.Cable(box, "lan0", cl, "c0")
	b.Cable(box, "wan0", isp, "i0")
	lanIP, wanIP, ispIP = reserved.IPv4(reserved.BlockISP, 1), reserved.IPv4(reserved.BlockBoxWAN, 2), reserved.IPv4(reserved.BlockBoxWAN, 1)
	b.Addr(box, "lan0", netip.PrefixFrom(lanIP, 24))
	b.Addr(cl, "c0", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 50), 24))
	b.Addr(box, "wan0", netip.PrefixFrom(wanIP, 24))
	b.Addr(isp, "i0", netip.PrefixFrom(ispIP, 24))
	return lanIP, wanIP, ispIP
}

// segment cables the box's ap0 to a client node apc in a /24 of its own; it gives the box's address.
func segment(b *netns.Bed, box *netns.Node) (netip.Addr, *netns.Node) {
	apc := b.Node("apc")
	b.Cable(box, "ap0", apc, "a0")
	apIP := reserved.IPv4(reserved.BlockInternet, 1)
	b.Addr(box, "ap0", netip.PrefixFrom(apIP, 24))
	b.Addr(apc, "a0", netip.PrefixFrom(reserved.IPv4(reserved.BlockInternet, 50), 24))
	return apIP, apc
}

// askIn sends one query from node n; nil when nothing answers within a second.
func askIn(t *testing.T, n *netns.Node, to netip.AddrPort, name string, tcp bool) (a *dns.Msg) {
	t.Helper()
	m := new(dns.Msg)
	m.SetQuestion(name, dns.TypeA)
	c := &dns.Client{Timeout: time.Second}
	if tcp {
		c.Net = "tcp"
	}
	_ = n.Do(func() error {
		r, _, err := c.Exchange(m, to.String())
		if err == nil {
			a = r
		}
		return nil
	})
	return a
}

// resolverIn is a resolver in node n that answers every A query with 192.0.2.7.
func resolverIn(t *testing.T, n *netns.Node, at netip.Addr) func() {
	t.Helper()
	var pc net.PacketConn
	if err := n.Do(func() (e error) { pc, e = net.ListenPacket("udp4", netip.AddrPortFrom(at, 53).String()); return e }); err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			k, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			q := new(dns.Msg)
			if q.Unpack(buf[:k]) != nil {
				continue
			}
			r := new(dns.Msg)
			r.SetReply(q)
			r.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: 1, Ttl: 60}, A: net.IPv4(192, 0, 2, 7)}}
			out, _ := r.Pack()
			_, _ = pc.WriteTo(out, from)
		}
	}()
	return func() { _ = pc.Close() }
}
