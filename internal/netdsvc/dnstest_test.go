//go:build !router

package netdsvc

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
)

func addrs(s ...string) []netip.Addr {
	var out []netip.Addr
	for _, x := range s {
		out = append(out, netip.MustParseAddr(x))
	}
	return out
}

// NETGAPS 3: the configured servers (custom, else the line's) and then the fallback ones, each
// once; the time and the answer of a server that answered, the reason of one that did not; an
// IPv6 server is named but not asked.
func TestDNSTest(t *testing.T) {
	clk := fake.New(time.Unix(1700000000, 0), time.UTC)
	answers := map[string]error{"192.0.2.53": nil, "192.0.2.54": context.DeadlineExceeded, "198.51.100.1": errRcode, "198.51.100.2": errNoAnswer,
		"198.51.100.3": errors.New("connection refused")}
	var asked []string
	tester := DNSTester{Clock: clk,
		Plan: func() (DNSPlan, error) {
			return DNSPlan{Fallback: addrs("192.0.2.53", "198.51.100.1", "198.51.100.2", "198.51.100.3", "2001:db8::53")}, nil
		},
		Line: func() []netip.Addr { return addrs("192.0.2.53", "192.0.2.54") },
		Ask: func(_ context.Context, s netip.Addr, name string) (netip.Addr, error) {
			if name != dnsProbeName {
				t.Errorf("name %s", name)
			}
			asked = append(asked, s.String())
			if s.String() == "192.0.2.53" {
				clk.Advance(12500 * time.Microsecond)
			}
			return netip.MustParseAddr("203.0.113.7"), answers[s.String()]
		}}
	tester.Ask = serial(tester.Ask)
	r := tester.Run(context.Background())
	checkDNSChecks(t, r, asked)
	if ms := r.DNS[0].Ms; ms == nil || *ms != 12.5 || r.DNS[0].Answer != "203.0.113.7" {
		t.Fatalf("first: %+v", r.DNS[0])
	}
	// custom servers replace the line's
	tester.Plan = func() (DNSPlan, error) { return DNSPlan{Upstreams: addrs("198.51.100.9")}, nil }
	if r := tester.Run(context.Background()); len(r.DNS) != 1 || r.DNS[0].Server != "198.51.100.9" {
		t.Fatalf("custom: %+v", r.DNS)
	}
}

// checkDNSChecks: one check per server in order, each with its role and outcome; an answer has a
// time and an address, a failure neither.
func checkDNSChecks(t *testing.T, r NetReply, asked []string) {
	t.Helper()
	want := []struct{ server, role, err string }{{"192.0.2.53", DNSConfigured, ""}, {"192.0.2.54", DNSConfigured, DNSTimeout},
		{"198.51.100.1", DNSFallback, DNSRefused}, {"198.51.100.2", DNSFallback, DNSNoAnswer}, {"198.51.100.3", DNSFallback, DNSFailed},
		{"2001:db8::53", DNSFallback, ""}}
	if len(r.DNS) != len(want) || len(asked) != 6 {
		t.Fatalf("%+v asked %v", r.DNS, asked)
	}
	for i, w := range want {
		c := r.DNS[i]
		if c.Server != w.server || c.Role != w.role || c.Error != w.err || c.OK != (w.err == "") || (c.Ms != nil) != c.OK || (c.Answer != "") != c.OK {
			t.Errorf("%d: %+v, want %+v", i, c, w)
		}
	}
}

// NETGAPS 3: no server at all, or a choice that does not load, is a refusal without a query.
func TestDNSTestRefusals(t *testing.T) {
	ask := func(context.Context, netip.Addr, string) (netip.Addr, error) {
		t.Fatal("asked")
		return netip.Addr{}, nil
	}
	clk := fake.New(time.Unix(1700000000, 0), time.UTC)
	none := DNSTester{Clock: clk, Ask: ask, Plan: func() (DNSPlan, error) { return DNSPlan{}, nil }, Line: func() []netip.Addr { return nil }}
	if r := none.Run(context.Background()); r.Code != CodeNoDNS || r.DNS != nil {
		t.Fatalf("none: %+v", r)
	}
	bad := DNSTester{Clock: clk, Ask: ask, Plan: func() (DNSPlan, error) { return DNSPlan{}, errors.New("dns_primary: invalid") }}
	if r := bad.Run(context.Background()); r.Code == "" || r.DNS != nil {
		t.Fatalf("bad plan: %+v", r)
	}
	many := make([]netip.Addr, 0, 10)
	for i := range 10 {
		many = append(many, netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)}))
	}
	if got := dnsTargets(many[:5], many); len(got) != dnsMaxServers {
		t.Fatalf("bounded: %d", len(got))
	}
}

// serial runs the fake's calls one at a time (they share a fake clock and a slice).
func serial(ask DNSAsk) DNSAsk {
	ch := make(chan struct{}, 1)
	return func(ctx context.Context, s netip.Addr, name string) (netip.Addr, error) {
		ch <- struct{}{}
		defer func() { <-ch }()
		return ask(ctx, s, name)
	}
}
