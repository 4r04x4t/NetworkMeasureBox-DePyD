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

	"nmb/internal/adblock/upstream"
	nmbclock "nmb/internal/clock"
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
		dir := t.TempDir()
		s := New(nmbclock.New(nil, nil), Store{Dir: dir})
		s.LANPath = filepath.Join(dir, "lan.json")
		s.pool.Exchange = func(ctx context.Context, to netip.AddrPort, q upstream.Question, dl func(time.Duration) time.Time) (a *dns.Msg, err error) {
			err = box.Do(func() (e error) { a, e = upstream.Exchange(ctx, to, q, dl); return e })
			return a, err
		}
		s.pool.Set([]netip.AddrPort{netip.AddrPortFrom(ispIP, 53)}, nil)
		s.rebuild()
		ctx, cancel := context.WithCancel(context.Background())
		defer func() { cancel(); s.ls.close(); s.closeSegs() }()
		raw, _ := json.Marshal(LAN{Link: "lan0", Addr: netip.PrefixFrom(lanIP, 24).String(), Segments: []Segment{{Link: "ap0", Addr: netip.PrefixFrom(apIP, 24).String()}}})
		if err := os.WriteFile(s.LANPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		_ = box.Do(func() error { s.followLAN(ctx); return nil })
		lan := netip.AddrPortFrom(lanIP, 53)
		m := new(dns.Msg)
		m.SetQuestion("www.example.com.", dns.TypeA)
		q, _ := m.Pack()
		sent := 0
		_ = cl.Do(func() error {
			c, err := net.Dial("udp4", lan.String())
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			for range 5000 {
				if _, err := c.Write(q); err == nil {
					sent++
				}
			}
			return nil
		})
		if a := askIn(t, apc, netip.AddrPortFrom(apIP, 53), "www.example.com.", false); a == nil {
			t.Fatal("the other segment's client was not answered during the flood")
		}
		time.Sleep(200 * time.Millisecond)
		st := s.h.Stats.Snapshot()
		if sent < 4000 || st.Limited < 1000 {
			t.Fatalf("sent %d, limited %d (queries %d)", sent, st.Limited, st.Queries)
		}
		// a source outside the served prefixes (an address of its own on the client's cable)
		// (routed back over the LAN: only the forwarder's own check stops it)
		foreign := reserved.IPv4(reserved.BlockBoxWAN, 77) // a WAN-side address, sent from the LAN cable
		b.Addr(cl, "c0", netip.PrefixFrom(foreign, 32))
		b.Route(box, netip.PrefixFrom(foreign, 32), reserved.IPv4(reserved.BlockISP, 50))
		if err := cl.Do(func() error {
			c, err := net.DialUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(foreign, 0)), net.UDPAddrFromAddrPort(lan))
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			_, err = c.Write(q)
			return err
		}); err != nil {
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
