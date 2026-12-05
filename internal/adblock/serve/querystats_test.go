//go:build !router

package serve

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func note(t *testing.T, h *Handler, name string, from netip.Addr) {
	t.Helper()
	askFrom(t, h, name, dns.TypeA, from)
}

// G4b-STATS: counts per name, blocked, hour and client hash; a client is never kept as an
// address; hours older than a day leave the report; a new day empties the tables.
func TestQueryStats(t *testing.T) {
	h, _, clk := newHandler()
	h.Query = NewQueryStats()
	a := netip.MustParseAddr("192.168.10.20")
	note(t, h, "ads.example.com.", a)
	note(t, h, "ADS.example.com.", a)
	note(t, h, "ok.example.", netip.Addr{})
	checkQueryReport(t, h.Query.Report(clk.Wall()))
	if NewQueryStats().clientHash(a) == h.Query.clientHash(a) {
		t.Fatal("the hash key is not fresh per start")
	}
	clk.Advance(Hours * time.Hour)
	if r := h.Query.Report(clk.Wall()); len(r.Hours) != 0 {
		t.Fatalf("old hours stay: %+v", r.Hours)
	}
	h.Query.Reset()
	if r := h.Query.Report(clk.Wall()); len(r.TopAsked)+len(r.TopClients) != 0 || r.Estimated {
		t.Fatal("reset")
	}
}

// checkQueryReport: the tops, the hour's counts and the client kept only as a hash.
func checkQueryReport(t *testing.T, r Report) {
	t.Helper()
	if fmt.Sprint(r.TopBlocked) != "[{ads.example.com 2}]" || fmt.Sprint(r.TopAsked) != "[{ads.example.com 2} {ok.example 1}]" {
		t.Fatalf("tops: %+v", r)
	}
	if len(r.Hours) != 1 || r.Hours[0].Queries != 3 || r.Hours[0].Blocked != 2 || *r.Hours[0].Share < 0.66 || r.Hours[0].Start%3600 != 0 {
		t.Fatalf("hours: %+v", r.Hours)
	}
	if len(r.TopClients) != 1 || r.TopClients[0].Count != 2 || strings.Contains(r.TopClients[0].Key, "192") || len(r.TopClients[0].Key) != 2*hashBytes {
		t.Fatalf("clients: %+v", r.TopClients)
	}
}

// G4b-BOUND: a flood of distinct names and sources keeps the tables within their caps.
func TestQueryStatsBounded(t *testing.T) {
	q := NewQueryStats()
	now := time.Unix(1700000000, 0)
	for i := range 5 * TopCap {
		q.Note(fmt.Sprintf("n%d.example.", i), i%2 == 0, netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)}), now)
	}
	q.mu.Lock()
	sizes := []int{len(q.asked), len(q.blocked), len(q.clients)}
	q.mu.Unlock()
	if sizes[0] > TopCap || sizes[1] > TopCap || sizes[2] > ClientCap {
		t.Fatalf("unbounded: %v", sizes)
	}
	if r := q.Report(now); !r.Estimated || len(r.TopAsked) != TopShown || len(r.Hours) != 1 || r.Hours[0].Queries != 5*TopCap {
		t.Fatalf("report: %v %d %+v", r.Estimated, len(r.TopAsked), r.Hours)
	}
}

// G4b-NIL: a handler without statistics answers as before.
func TestQueryStatsNil(t *testing.T) {
	h, _, _ := newHandler()
	note(t, h, "ok.example.", netip.MustParseAddr("192.0.2.1"))
}
