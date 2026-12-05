//go:build !router

package llmbundle

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/miekg/dns"
)

// The DNS probes of a fresh bundle (Python's _get_dns_telemetry_matrix and
// _detect_dns_interception): an A query for a fixed name, twice (cold, then warm from the
// resolver's cache), with the AD bit asked; and a query to an address where no DNS server
// exists, which nothing should answer.

const (
	dnsName       = "cloudflare.com."
	dnsWait       = 1200 * time.Millisecond
	interceptWait = 1500 * time.Millisecond
	// interceptAddr is TEST-NET-1 (RFC 5737): never a real server.
	interceptAddr = "192.0.2.53:53"
)

func dnsQuery() *dns.Msg {
	m := new(dns.Msg)
	m.SetQuestion(dnsName, dns.TypeA)
	m.AuthenticatedData = true
	return m
}

// DNSAsk asks server twice and gives the cold and warm times.
func DNSAsk(ctx context.Context, server netip.Addr) (DNSAnswer, error) {
	c := &dns.Client{Net: "udp", Timeout: dnsWait}
	addr := netip.AddrPortFrom(server, 53).String()
	r1, cold, err := c.ExchangeContext(ctx, dnsQuery(), addr)
	if err != nil {
		return DNSAnswer{}, err
	}
	a := DNSAnswer{Cold: cold, AD: r1.AuthenticatedData, Rcode: r1.Rcode, Answers: len(r1.Answer)}
	if _, warm, err := c.ExchangeContext(ctx, dnsQuery(), addr); err == nil {
		a.Warm = warm
	}
	return a, nil
}

// Intercept sends one query where no server exists; any answer means something on the path
// intercepts port 53.
func Intercept(ctx context.Context) (bool, error) {
	c := &dns.Client{Net: "udp", Timeout: interceptWait}
	_, _, err := c.ExchangeContext(ctx, dnsQuery(), interceptAddr)
	var ne net.Error
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &ne) && ne.Timeout():
		return false, nil
	case errors.Is(err, context.DeadlineExceeded):
		return false, nil
	}
	return false, err
}
