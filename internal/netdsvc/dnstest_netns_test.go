//go:build !router

package netdsvc

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"

	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// NETGAPS 3 on real kernel namespaces: AskUDP gets the A record from a resolver on the cable
// with its time; a fallback address where nothing answers is a timeout within the bound.
func TestDNSTestInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := b.Node("a"), b.Node("z")
		b.Cable(a, "v0", z, "v1")
		b.Addr(a, "v0", netip.PrefixFrom(wan(1), 24))
		b.Addr(z, "v1", netip.PrefixFrom(wan(2), 24))
		var pc net.PacketConn
		if err := z.Do(func() (err error) {
			pc, err = net.ListenPacket("udp4", netip.AddrPortFrom(wan(2), 53).String())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		srv := &dns.Server{PacketConn: pc, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
			m := new(dns.Msg)
			m.SetReply(q)
			m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A: net.IPv4(203, 0, 113, 7)}}
			_ = w.WriteMsg(m)
		})}
		go func() { _ = srv.ActivateAndServe() }()
		defer func() { _ = srv.Shutdown() }()
		tester := DNSTester{Clock: clock.New(time.Unix(1700000000, 0), time.UTC),
			Plan: func() (DNSPlan, error) {
				return DNSPlan{Upstreams: []netip.Addr{wan(2)}, Fallback: []netip.Addr{wan(3)}}, nil
			},
			Ask: func(ctx context.Context, s netip.Addr, name string) (ip netip.Addr, err error) {
				derr := a.Do(func() error { ip, err = AskUDP(ctx, s, name); return nil })
				if derr != nil {
					return netip.Addr{}, derr
				}
				return ip, err
			}}
		start := time.Now()
		r := tester.Run(tier.RealDeadline(t, 10*time.Second))
		if took := time.Since(start); took > 3*time.Second {
			t.Fatalf("took %v", took)
		}
		if len(r.DNS) != 2 || !r.DNS[0].OK || r.DNS[0].Answer != "203.0.113.7" || r.DNS[1].OK || r.DNS[1].Error != DNSTimeout {
			t.Fatalf("%+v", r.DNS)
		}
	})
}

// LEFTOVERS-1 item 2: an IPv6 resolver on the cable is asked over UDP and answers with its time.
func TestDNSTestIPv6InNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := b.Node("a"), b.Node("z")
		b.Cable(a, "v0", z, "v1")
		srvAddr, cliAddr := reserved.IPv6(53, 2), reserved.IPv6(53, 1)
		b.Addr(a, "v0", netip.PrefixFrom(cliAddr, 64))
		b.Addr(z, "v1", netip.PrefixFrom(srvAddr, 64))
		var pc net.PacketConn
		if err := z.Do(func() (err error) { pc, err = listenUDP6(netip.AddrPortFrom(srvAddr, 53)); return err }); err != nil {
			t.Fatal(err)
		}
		srv := &dns.Server{PacketConn: pc, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
			m := new(dns.Msg)
			m.SetReply(q)
			m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A: net.IPv4(203, 0, 113, 8)}}
			_ = w.WriteMsg(m)
		})}
		go func() { _ = srv.ActivateAndServe() }()
		defer func() { _ = srv.Shutdown() }()
		tester := DNSTester{Clock: clock.New(time.Unix(1700000000, 0), time.UTC),
			Plan: func() (DNSPlan, error) { return DNSPlan{Upstreams: []netip.Addr{srvAddr}}, nil },
			Ask: func(ctx context.Context, s netip.Addr, name string) (ip netip.Addr, err error) {
				derr := a.Do(func() error { ip, err = AskUDP(ctx, s, name); return nil })
				if derr != nil {
					return netip.Addr{}, derr
				}
				return ip, err
			}}
		r := tester.Run(tier.RealDeadline(t, 10*time.Second))
		if len(r.DNS) != 1 || !r.DNS[0].OK || r.DNS[0].Server != srvAddr.String() || r.DNS[0].Answer != "203.0.113.8" {
			t.Fatalf("%+v", r.DNS)
		}
	})
}

// listenUDP6 listens on ap once duplicate address detection lets the address be used.
func listenUDP6(ap netip.AddrPort) (pc net.PacketConn, err error) {
	for range 50 {
		if pc, err = net.ListenPacket("udp6", ap.String()); err == nil {
			return pc, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, err
}
