//go:build !router

package svc

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// SEC-FLOOD: a client flooding the forwarder is cut to its rate and counted, another segment's
// client is still answered at once; a source outside the served prefixes gets nothing.
func TestDNSFloodInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, isp := b.Node("box"), b.Node("cl"), b.Node("isp")
		lanIP, _, ispIP := topology(b, box, cl, isp)
		apIP, apc := segment(b, box)
		stopFake := resolverIn(t, isp, ispIP)
		defer stopFake()
		s := bedService(t, box, ispIP)
		s.rebuild()
		ctx, cancel := context.WithCancel(context.Background())
		defer func() { cancel(); s.ls.close(); s.closeSegs() }()
		publishLAN(t, s, lanIP, Segment{Link: "ap0", Addr: netip.PrefixFrom(apIP, 24).String()})
		_ = box.Do(func() error { s.followLAN(ctx); return nil })
		lan := netip.AddrPortFrom(lanIP, 53)
		q := queryA(t)
		sent := floodUDP(cl, lan, q, floodQueries)
		if a := askIn(t, apc, netip.AddrPortFrom(apIP, 53), "www.example.com.", false); a == nil {
			t.Fatal("the other segment's client was not answered during the flood")
		}
		time.Sleep(200 * time.Millisecond)
		st := s.h.Stats.Snapshot()
		if sent < floodMinSent || st.Limited < floodMinLimited {
			t.Fatalf("sent %d, limited %d (queries %d)", sent, st.Limited, st.Queries)
		}
		// a source outside the served prefixes (an address of its own on the client's cable)
		// (routed back over the LAN: only the forwarder's own check stops it)
		foreign := reserved.IPv4(reserved.BlockBoxWAN, 77) // a WAN-side address, sent from the LAN cable
		b.Addr(cl, "c0", netip.PrefixFrom(foreign, 32))
		b.Route(box, netip.PrefixFrom(foreign, 32), reserved.IPv4(reserved.BlockISP, 50))
		if err := cl.Do(func() error { return sendFrom(foreign, lan, q) }); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		if s.h.Stats.Foreign.Load() == 0 {
			t.Fatalf("a foreign source was not counted: %+v", s.h.Stats.Snapshot())
		}
		if r := s.Call(Request{Verb: "client_qps.set", QPS: 5}); r.OK {
			t.Fatal("qps 5 taken")
		}
		if r := s.Call(Request{Verb: "client_qps.set", QPS: 50}); !r.OK || s.Status().ClientQPS != 50 {
			t.Fatalf("qps 50: %+v", r)
		}
	})
}

// The flood size and what must at least be sent and rate limited of it.
const (
	floodQueries    = 5000
	floodMinSent    = 4000
	floodMinLimited = 1000
)

// queryA is a packed A query for www.example.com.
func queryA(t *testing.T) []byte {
	m := new(dns.Msg)
	m.SetQuestion("www.example.com.", dns.TypeA)
	q, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// floodUDP sends q n times from node cl to the server at to and returns how many were sent.
func floodUDP(cl *netns.Node, to netip.AddrPort, q []byte, n int) (sent int) {
	_ = cl.Do(func() error {
		c, err := net.Dial("udp4", to.String())
		if err != nil {
			return err
		}
		defer func() { _ = c.Close() }()
		for range n {
			if _, err := c.Write(q); err == nil {
				sent++
			}
		}
		return nil
	})
	return sent
}

// sendFrom sends q once to the server at to from the local address from.
func sendFrom(from netip.Addr, to netip.AddrPort, q []byte) error {
	c, err := net.DialUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(from, 0)), net.UDPAddrFromAddrPort(to))
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	_, err = c.Write(q)
	return err
}
