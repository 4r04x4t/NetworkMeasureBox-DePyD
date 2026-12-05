//go:build linux && !router

package serve

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"nmb/internal/testbed/tier"

	"github.com/miekg/dns"

	"nmb/internal/adblock/cache"
	"nmb/internal/clock"
)

// TestHarnessBucket (package SEC-FLOOD2) runs only from tools/flood-harness.sh: as user
// nmb-adblock under the [Service] settings of packaging/systemd/nmb-adblock.service, in a
// namespace of its own. The real UDP loop serves port 53 on loopback; a flood from one source is
// cut to the bucket, ANY is refused, and a source outside the served prefix gets nothing.
func TestHarnessBucket(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_FLOOD_HARNESS") // tools/flood-harness.sh
	clk := clock.New(nil, nil)
	up := &fakeUp{}
	served := netip.MustParsePrefix("127.0.0.0/30") // 127.0.0.1-3; 127.0.0.9 is foreign
	h := &Handler{Clock: clk, Cache: &cache.Cache{Clock: clk, MaxTTL: time.Minute}, Up: up, Stats: &Stats{},
		Limit: NewClientLimit(50), Allowed: served.Contains}
	h.Policy.Store(&Policy{})
	pc, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:53")))
	if err != nil {
		t.Fatalf("bind 53: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.UDP(ctx, pc)
	defer func() { _ = pc.Close() }()
	send := func(from string, qtype uint16, n int) {
		c, err := net.DialUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(from+":0")), net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:53")))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		m := new(dns.Msg)
		m.SetQuestion("www.example.com.", qtype)
		b, _ := m.Pack()
		for range n {
			_, _ = c.Write(b)
		}
	}
	send("127.0.0.2", dns.TypeA, 2000)
	send("127.0.0.3", dns.TypeANY, 1)
	send("127.0.0.9", dns.TypeA, 5)
	time.Sleep(500 * time.Millisecond)
	s := h.Stats.Snapshot()
	if s.Limited < 1000 || s.Refused != 1 || s.Foreign != 5 {
		t.Fatalf("counts %+v", s)
	}
	t.Logf("limited %d, refused ANY %d, foreign %d, queries %d", s.Limited, s.Refused, s.Foreign, s.Queries)
}
