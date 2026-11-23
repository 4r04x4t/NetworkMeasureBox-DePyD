package netx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
)

const (
	// maxNameservers is the number of name servers the resolver uses (resolv.conf(5): MAXNS).
	maxNameservers = 3
	// resolvConfLimit bounds the file.
	resolvConfLimit = 64 << 10
	dnsPort         = 53
)

// ErrNoNameserver is the error of a resolver without a name server: it fails closed instead of
// asking the loopback address, which Go's own reader falls back to.
var ErrNoNameserver = errors.New("netx: no name server in resolv.conf")

// Nameservers reads the name servers of src.ResolvConf (port 53).
func Nameservers(src Sources) ([]netip.AddrPort, error) {
	data, err := readLimited(src.ResolvConf, resolvConfLimit)
	if err != nil {
		return nil, fmt.Errorf("netx: resolv.conf: %w", err)
	}
	return ParseResolvConf(data)
}

// ParseResolvConf takes the "nameserver <ip>" lines of resolv.conf(5) text: at most the first
// three, IP literals without a zone (a zoned link-local server would need the interface table),
// in file order. Comments (# or ;), other keywords and bad lines are ignored, as the C library
// and Go ignore them. No server is ErrNoNameserver.
func ParseResolvConf(data []byte) ([]netip.AddrPort, error) {
	var out []netip.AddrPort
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() && len(out) < maxNameservers {
		f := strings.Fields(sc.Text())
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		ip, err := netip.ParseAddr(f[1])
		if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
			continue
		}
		out = append(out, netip.AddrPortFrom(ip.Unmap(), dnsPort))
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("netx: resolv.conf: %w", err)
	}
	if len(out) == 0 {
		return nil, ErrNoNameserver
	}
	return out, nil
}

// Resolver looks names up through the name servers it was given, over the dialer's sockets (so a
// pinned dialer asks over its link). It is Go's own resolver (PreferGo); only the server it talks
// to is chosen here, one after the other on each new exchange.
type Resolver struct {
	servers []netip.AddrPort
	dialer  Dialer
	next    atomic.Uint32
	r       *net.Resolver
}

// NewResolver is a resolver over servers; none is ErrNoNameserver.
func NewResolver(d Dialer, servers []netip.AddrPort) (*Resolver, error) {
	if len(servers) == 0 {
		return nil, ErrNoNameserver
	}
	res := &Resolver{servers: append([]netip.AddrPort(nil), servers...), dialer: d}
	res.r = &net.Resolver{PreferGo: true, Dial: res.dial}
	return res, nil
}

// dial is the hook of Go's resolver: the address it names (from its own reading of resolv.conf,
// or its loopback fallback) is ignored, the next server of the list is dialled instead. A failed
// dial names the server really asked (round 2, F9c), not the one Go meant.
func (res *Resolver) dial(ctx context.Context, network, _ string) (net.Conn, error) {
	ap := res.servers[int(res.next.Add(1)-1)%len(res.servers)]
	var c net.Conn
	var err error
	switch network {
	case "udp", "udp4", "udp6":
		c, err = res.dialer.DialUDP(ctx, "udp", ap.String())
	case "tcp", "tcp4", "tcp6":
		c, err = res.dialer.DialContext(ctx, "tcp", ap.String())
	default:
		return nil, fmt.Errorf("%w: %q", ErrBadNetwork, network)
	}
	if err != nil {
		return nil, fmt.Errorf("netx: name server %s: %w", ap, err)
	}
	return c, nil
}

// Lookup gives the addresses of host: an IP literal is returned as it is, without a query;
// network is "ip", "ip4" or "ip6".
func (res *Resolver) Lookup(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip}, nil
	}
	addrs, err := res.r.LookupNetIP(ctx, network, host)
	if err != nil {
		return nil, fmt.Errorf("netx: lookup: %w", err)
	}
	return addrs, nil
}
