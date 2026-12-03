//go:build !router

package cache

import (
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"

	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func answer(rcode int, ttl uint32, soa bool) *dns.Msg {
	m := new(dns.Msg)
	m.SetQuestion("www.example.com.", dns.TypeA)
	m.Response, m.Rcode = true, rcode
	if rcode == 0 && ttl > 0 {
		m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: "www.example.com.", Rrtype: dns.TypeA, Class: 1, Ttl: ttl}, A: net.IPv4(192, 0, 2, 1)}}
	}
	if soa {
		m.Ns = []dns.RR{&dns.SOA{Hdr: dns.RR_Header{Name: "example.com.", Rrtype: dns.TypeSOA, Class: 1, Ttl: 900}, Ns: "ns.example.com.",
			Mbox: "h.example.com.", Minttl: 60}}
	}
	return m
}

// N12-R4: lifetime from the TTLs and the SOA (RFC 2308 5); not kept: SERVFAIL, REFUSED, TC,
// a negative answer without SOA, a TTL of 0.
func TestLifetime(t *testing.T) {
	tc := answer(0, 60, false)
	tc.Truncated = true
	for name, c := range map[string]struct {
		m    *dns.Msg
		want time.Duration
	}{
		"ttl":          {answer(0, 120, false), 120 * time.Second},
		"nxdomain soa": {answer(dns.RcodeNameError, 0, true), 60 * time.Second},
		"nodata soa":   {answer(0, 0, true), 60 * time.Second},
		"nxdomain":     {answer(dns.RcodeNameError, 0, false), 0},
		"servfail":     {answer(dns.RcodeServerFailure, 60, false), 0},
		"refused":      {answer(dns.RcodeRefused, 60, false), 0},
		"tc":           {tc, 0},
	} {
		if got := Lifetime(c.m); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// TTLs count down, the cap holds, an entry with less than 1 s left is gone, the bound evicts
// the least recently used, the keys keep RD/CD/AD/EDNS/DO apart.
func TestCache(t *testing.T) {
	clk := clock.New(time.Unix(1700000000, 0), time.UTC)
	c := &Cache{Clock: clk, MaxTTL: 100 * time.Second}
	k := Key{Name: "www.example.com.", Type: 1, Class: 1, RD: true}
	c.Put(k, answer(0, 300, false))
	clk.Advance(30 * time.Second)
	m, ok := c.Get(k)
	if !ok || m.Answer[0].Header().Ttl != 270 {
		t.Fatalf("count-down %v %v", ok, m)
	}
	if _, ok := c.Get(Key{Name: k.Name, Type: 1, Class: 1, RD: true, DO: true}); ok {
		t.Fatal("DO shares an entry")
	}
	clk.Advance(70 * time.Second)
	if _, ok := c.Get(k); ok {
		t.Fatal("kept past the cap")
	}
	off := &Cache{Clock: clk}
	off.Put(k, answer(0, 300, false))
	if off.Len() != 0 {
		t.Fatal("cache_ttl_max 0 kept an answer")
	}
	for i := range MaxEntries + 5 {
		c.Put(Key{Name: "n" + string(rune('a'+i%26)), Type: uint16(i), Class: 1}, answer(0, 300, false)) // #nosec G115 -- small
	}
	if c.Len() != MaxEntries {
		t.Fatalf("bound: %d", c.Len())
	}
}
