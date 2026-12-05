//go:build !router

package serve

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"

	"nmb/internal/adblock/upstream"
)

// countAllowed counts the tries of a at the times at(i) for i below n that the limit allows.
func countAllowed(l *ClientLimit, a netip.Addr, n int, at func(int) time.Duration) int {
	ok := 0
	for i := range n {
		if l.Allow(a, at(i)) {
			ok++
		}
	}
	return ok
}

// checkBurstThenRate: a client gets its burst at once, then the rate; another client is apart.
func checkBurstThenRate(t *testing.T, l *ClientLimit, a, b netip.Addr) {
	t.Helper()
	if ok := countAllowed(l, a, 500, func(int) time.Duration { return 0 }); ok != 200 {
		t.Fatalf("burst: %d, want 200", ok)
	}
	if !l.Allow(b, 0) {
		t.Fatal("another client was limited")
	}
	// one second at 1000 tries
	if ok := countAllowed(l, a, 1000, func(i int) time.Duration { return time.Duration(i+1) * time.Millisecond }); ok < 95 || ok > 105 {
		t.Fatalf("rate: %d in a second, want about 100", ok)
	}
}

// SEC-FLOOD: the bucket takes its burst, then the rate; clients are apart; the table is bounded.
func TestClientLimit(t *testing.T) {
	l := NewClientLimit(100)
	a, b := netip.MustParseAddr("192.168.1.10"), netip.MustParseAddr("192.168.1.11")
	checkBurstThenRate(t, l, a, b)
	if !l.Allow(netip.MustParseAddr("::ffff:192.168.1.11"), time.Second) {
		t.Fatal("a mapped address is not the same client")
	}
	for i := range maxClients + 100 {
		l.Allow(netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)}), 2*time.Second)
	}
	if len(l.buckets) > maxClients {
		t.Fatalf("%d buckets", len(l.buckets))
	}
	l.Allow(netip.MustParseAddr("10.200.0.1"), 10*time.Second) // the idle ones are swept
	if len(l.buckets) > 2 {
		t.Fatalf("not swept: %d", len(l.buckets))
	}
	var none *ClientLimit
	if !none.Allow(a, 0) {
		t.Fatal("nil limit")
	}
	if NewClientLimit(1).rate != minQPS || NewClientLimit(1<<30).rate != maxQPS {
		t.Fatal("not clamped")
	}
}

// SEC-FLOOD: ANY is refused and counted, nothing asked upstream.
func TestRefuseAny(t *testing.T) {
	h, up, _ := newHandler()
	r := ask(t, h, "example.com.", func(m *dns.Msg) { m.Question[0].Qtype = dns.TypeANY })
	if r.Rcode != dns.RcodeRefused || len(up.asked) != 0 || h.Stats.RefusedAny.Load() != 1 {
		t.Fatalf("rcode %d asked %d refused %d", r.Rcode, len(up.asked), h.Stats.RefusedAny.Load())
	}
}

// SEC-FLOOD: a UDP answer is never larger than the client's size (512 without EDNS, its EDNS
// size up to 1232) and is cut with TC: the forwarder amplifies nothing beyond that.
func TestUDPAnswerCap(t *testing.T) {
	h, up, _ := newHandler()
	h.Up = bigUp{up}
	for _, edns := range []int{0, 1232, 4096} {
		r := new(dns.Msg)
		r.SetQuestion("big.example.", dns.TypeA)
		if edns > 0 {
			r.SetEdns0(uint16(edns), false) // #nosec G115 -- small
		}
		raw, _ := r.Pack()
		out := h.Answer(context.Background(), raw, false)
		limit := 512
		if edns > 0 {
			limit = min(edns, 1232)
		}
		m := new(dns.Msg)
		if len(out) > limit || m.Unpack(out) != nil || !m.Truncated {
			t.Fatalf("edns %d: %d bytes (limit %d), tc %v", edns, len(out), limit, m.Truncated)
		}
	}
}

type bigUp struct{ *fakeUp }

func (b bigUp) Forward(_ context.Context, q upstream.Question) (*dns.Msg, error) {
	r := new(dns.Msg)
	r.SetQuestion(q.Name, q.Type)
	r.Response = true
	for i := range 200 {
		r.Answer = append(r.Answer, &dns.A{Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: 1, Ttl: 60},
			A: net.IPv4(192, 0, 2, byte(i))})
	}
	return r, nil
}

// SEC-FLOOD: the source check and the bucket drop before any answer, and are counted.
func TestAdmit(t *testing.T) {
	h, _, _ := newHandler()
	lan := netip.MustParsePrefix("192.168.1.0/24")
	h.Allowed = lan.Contains
	h.Limit = NewClientLimit(10)
	if h.admit(netip.MustParseAddr("203.0.113.5")) || h.Stats.Foreign.Load() != 1 {
		t.Fatal("a foreign source was admitted")
	}
	in := netip.MustParseAddr("192.168.1.20")
	n := 0
	for range 100 {
		if h.admit(in) {
			n++
		}
	}
	if n != 20 || h.Stats.Limited.Load() != 80 {
		t.Fatalf("admitted %d, limited %d", n, h.Stats.Limited.Load())
	}
}
