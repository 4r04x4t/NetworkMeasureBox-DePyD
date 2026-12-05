//go:build !router

package serve

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// ADB-LISTS 3: the ring keeps the newest LogCap entries, answers newest first within LogShown,
// and an unknown type or source reads as such.
func TestQueryLogRing(t *testing.T) {
	var l QueryLog
	at := time.Unix(1700000000, 0)
	for i := range LogCap + 5 {
		l.Add(at, netip.MustParseAddr("192.0.2.1"), fmt.Sprintf("n%d.example.", i), dns.TypeAAAA, false, "forwarded")
	}
	all := l.Find(Filter{})
	if len(all) != LogShown || all[0].Name != fmt.Sprintf("n%d.example", LogCap+4) || all[0].Type != "AAAA" {
		t.Fatalf("%d %+v", len(all), all[0])
	}
	if f := l.Find(Filter{Name: "n4.", Limit: 5}); len(f) != 0 {
		t.Fatalf("an entry past the ring is kept: %+v", f)
	}
	l.Add(at, netip.Addr{}, "x.example.", 65280, true, "list")
	if e := l.Find(Filter{Limit: 1})[0]; e.Client != "" || e.Type != "TYPE65280" || !e.Blocked {
		t.Fatalf("%+v", e)
	}
	var none *QueryLog
	none.Add(at, netip.Addr{}, "x.", 1, false, "")
	if none.On() || len(none.Find(Filter{})) != 0 {
		t.Fatal("nil log")
	}
}

// Owner 2026-12-05: the log keeps a client only as the statistics' anonymous code, never its
// address; without a code function it keeps no client at all (fail closed).
func TestQueryLogAnonymousClients(t *testing.T) {
	q := NewQueryStats()
	l := QueryLog{Code: q.ClientCode}
	at := time.Unix(1700000000, 0)
	from := netip.MustParseAddr("192.0.2.77")
	l.Add(at, from, "a.example.", dns.TypeA, false, "forwarded")
	q.Note("a.example.", false, from, at)
	e := l.Find(Filter{})[0]
	if e.Client == "" || e.Client == from.String() || e.Client != q.Report(at).TopClients[0].Key {
		t.Fatalf("client %q, stats %+v", e.Client, q.Report(at).TopClients)
	}
	if f := l.Find(Filter{Client: from.String()}); len(f) != 0 {
		t.Fatalf("found by address: %+v", f)
	}
	if f := l.Find(Filter{Client: e.Client}); len(f) != 1 {
		t.Fatalf("not found by code: %+v", f)
	}
	var bare QueryLog
	bare.Add(at, from, "b.example.", dns.TypeA, false, "forwarded")
	if c := bare.Find(Filter{})[0].Client; c != "" {
		t.Fatalf("kept %q without a code function", c)
	}
}
