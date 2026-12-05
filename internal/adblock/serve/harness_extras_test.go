//go:build linux && !router

package serve

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/tier"

	"github.com/miekg/dns"

	"nmb/internal/adblock/cache"
	"nmb/internal/clock"
)

// harnessAsk sends one query from the source from to the real UDP loop and reads its answer.
func harnessAsk(t *testing.T, clk clock.Clock, from, name string, qtype uint16) *dns.Msg {
	t.Helper()
	c, err := net.DialUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(from+":0")), net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:53")))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	m := new(dns.Msg)
	m.SetQuestion(name, qtype)
	b, _ := m.Pack()
	if _, err := c.Write(b); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(clk.Wall().Add(2 * time.Second))
	buf := make([]byte, dns.MaxMsgSize)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatalf("%s %s: %v", from, name, err)
	}
	r := new(dns.Msg)
	if err := r.Unpack(buf[:n]); err != nil {
		t.Fatal(err)
	}
	return r
}

// TestHarnessExtras (package G4) runs only from tools/adblock-extras-harness.sh: as user
// nmb-adblock under the [Service] settings of packaging/systemd/nmb-adblock.service, in a
// namespace of its own (G4b: the statistics on the same loop). The real UDP loop serves port 53 on loopback; 127.0.0.0/30 is the owner's
// segment, 127.0.0.4/30 a guest one (served, not the owner's). G4a: a local name is answered
// to the owner's source only; the guest's query goes on to the upstream.
func TestHarnessExtras(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_ADBLOCK_HARNESS") // tools/adblock-extras-harness.sh
	clk := clock.New(nil, nil)
	up := &fakeUp{}
	owner, served := netip.MustParsePrefix("127.0.0.0/30"), netip.MustParsePrefix("127.0.0.0/29")
	h := &Handler{Clock: clk, Cache: &cache.Cache{Clock: clk, MaxTTL: time.Minute}, Up: up, Stats: &Stats{},
		Limit: NewClientLimit(DefaultQPS), Allowed: served.Contains, Owner: owner.Contains, Query: NewQueryStats()}
	h.Policy.Store(&Policy{Records: Records{"nas.test.": {netip.MustParseAddr("198.51.100.5")}}})
	pc, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:53")))
	if err != nil {
		t.Fatalf("bind 53: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.UDP(ctx, pc)
	defer func() { _ = pc.Close() }()
	r := harnessAsk(t, clk, "127.0.0.2", "nas.test.", dns.TypeA)
	if len(r.Answer) != 1 || r.Answer[0].(*dns.A).A.String() != "198.51.100.5" || !r.Authoritative {
		t.Fatalf("owner: %v", r)
	}
	r = harnessAsk(t, clk, "127.0.0.5", "nas.test.", dns.TypeA)
	if len(r.Answer) != 1 || r.Answer[0].(*dns.A).A.String() == "198.51.100.5" {
		t.Fatalf("guest saw the record: %v", r)
	}
	rep := h.Query.Report(clk.Wall())
	if len(rep.TopClients) != 2 || len(rep.Hours) != 1 || rep.Hours[0].Queries != 2 || fmt.Sprint(rep.TopAsked) != "[{nas.test 2}]" {
		t.Fatalf("G4b statistics: %+v", rep)
	}
	for _, e := range rep.TopClients {
		if strings.Contains(e.Key, "127.") {
			t.Fatalf("G4b: a client kept as an address: %+v", rep.TopClients)
		}
	}
	t.Logf("G4b: 2 queries counted per name and hour, 2 clients as hashes")
	t.Logf("G4a: owner got the local name, guest got the upstream's answer (%d upstream questions)", len(up.asked))
}
