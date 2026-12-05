//go:build !router

package netdsvc

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/miekg/dns"

	"nmb/internal/clock"
	"nmb/netd/mode"
)

// The DNS test (package NETGAPS item 3; Python's /api/network/dns/test): net.dns_test asks
// each resolver of the DNS choice (dnsplan.go: dns_primary and dns_secondary in custom mode,
// else the line's resolvers) and each fallback server for the A record of a fixed name, all at
// once, each at most dnsWait, and answers the time and the first address or why not. Switching to
// the fallback list and back are net.set changes of the [network] DNS keys with their timed
// confirm (nmbd). IPv6 servers are asked the same way (package LEFTOVERS-1 item 2: nmb-netd's unit
// allows AF_INET6 for it; nothing in nmb-netd listens on an IPv6 or dual-stack socket).

// OpNetDNSTest is the verb.
const OpNetDNSTest = "net.dns_test"

// The test's limits.
const (
	dnsProbeName  = "example.com." // RFC 2606, answered by every public resolver
	dnsWait       = 1500 * time.Millisecond
	dnsMaxServers = 6
)

// Roles and failure codes of a check.
const (
	DNSConfigured = "configured"
	DNSFallback   = "fallback"
	DNSTimeout    = "timeout"
	DNSNoAnswer   = "no_answer"
	DNSRefused    = "rcode"
	DNSFailed     = "failed"
	CodeNoDNS     = "no_resolver"
)

// DNSCheck is one server's result; Ms and Answer are absent when it did not answer.
type DNSCheck struct {
	Server string   `json:"server"`
	Role   string   `json:"role"`
	OK     bool     `json:"ok"`
	Ms     *float64 `json:"ms,omitempty"`
	Answer string   `json:"answer,omitempty"`
	Error  string   `json:"error,omitempty"`
}

// DNSAsk asks server for name's A record.
type DNSAsk func(ctx context.Context, server netip.Addr, name string) (netip.Addr, error)

// errNoAnswer and errRcode are DNSAsk's answers without an address.
var (
	errNoAnswer = errors.New("dns: no A record")
	errRcode    = errors.New("dns: refused")
)

// DNSTester runs net.dns_test.
type DNSTester struct {
	Plan  func() (DNSPlan, error)
	Line  func() []netip.Addr // the line's resolvers
	Ask   DNSAsk
	Clock clock.Clock
}

type dnsTarget struct {
	addr netip.Addr
	role string
}

// Run answers the verb.
func (t DNSTester) Run(ctx context.Context) NetReply {
	p, err := t.Plan()
	if err != nil {
		return NetReply{Code: mode.CodeInvalid}
	}
	conf := p.Upstreams
	if len(conf) == 0 && t.Line != nil {
		conf = t.Line()
	}
	targets := dnsTargets(conf, p.Fallback)
	if len(targets) == 0 {
		return NetReply{Code: CodeNoDNS}
	}
	out := make([]DNSCheck, len(targets))
	var wg sync.WaitGroup
	for i, tg := range targets {
		wg.Add(1)
		go func() { defer wg.Done(); out[i] = t.check(ctx, tg) }()
	}
	wg.Wait()
	return NetReply{DNS: out}
}

// dnsTargets: the configured servers, then the fallback ones not among them, at most
// dnsMaxServers.
func dnsTargets(conf, fallback []netip.Addr) []dnsTarget {
	var out []dnsTarget
	seen := map[netip.Addr]bool{}
	for _, l := range []struct {
		as   []netip.Addr
		role string
	}{{conf, DNSConfigured}, {fallback, DNSFallback}} {
		for _, a := range l.as {
			if !seen[a] && len(out) < dnsMaxServers {
				seen[a] = true
				out = append(out, dnsTarget{a.Unmap(), l.role})
			}
		}
	}
	return out
}

func (t DNSTester) check(ctx context.Context, tg dnsTarget) DNSCheck {
	c := DNSCheck{Server: tg.addr.String(), Role: tg.role}
	ctx, cancel := t.Clock.WithTimeout(ctx, dnsWait)
	defer cancel()
	start := t.Clock.Mono()
	a, err := t.Ask(ctx, tg.addr, dnsProbeName)
	if err != nil {
		c.Error = dnsCode(err)
		return c
	}
	ms := float64(t.Clock.Mono().Sub(start).Microseconds()) / 1000
	c.OK, c.Ms, c.Answer = true, &ms, a.String()
	return c
}

func dnsCode(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, errNoAnswer):
		return DNSNoAnswer
	case errors.Is(err, errRcode):
		return DNSRefused
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return DNSTimeout
	}
	return DNSFailed
}

// AskUDP is DNSAsk over UDP port 53 (one query, recursion desired).
func AskUDP(ctx context.Context, server netip.Addr, name string) (netip.Addr, error) {
	q := new(dns.Msg)
	q.SetQuestion(name, dns.TypeA)
	cl := &dns.Client{Net: "udp", Timeout: dnsWait}
	in, _, err := cl.ExchangeContext(ctx, q, netip.AddrPortFrom(server, 53).String())
	if err != nil {
		return netip.Addr{}, err
	}
	if in.Rcode != dns.RcodeSuccess {
		return netip.Addr{}, errRcode
	}
	for _, rr := range in.Answer {
		if a, ok := rr.(*dns.A); ok {
			if ip, ok := netip.AddrFromSlice(a.A.To4()); ok {
				return ip, nil
			}
		}
	}
	return netip.Addr{}, errNoAnswer
}
