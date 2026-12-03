package link

import (
	"bytes"
	"net/netip"
	"sort"
	"strings"
)

// Resolver limits (brief N-01 3.6): three nameserver lines (glibc MAXNS, musl the same), six
// search domains in at most 256 bytes.
const (
	MaxServers   = 3
	MaxSearch    = 6
	MaxSearchLen = 256
)

// Learned is what one uplink learned (DHCP, IPCP, RDNSS) with its default-route metric.
type Learned struct {
	Link    int32
	Metric  uint32
	Servers []netip.Addr
	Search  []string
}

// ResolverIn is the composer's input.
type ResolverIn struct {
	Override  []netip.Addr // M-12's fallback
	Blocker   netip.Addr   // N-12 serves the box
	Custom    []netip.Addr // dns_mode custom: dns_primary, dns_secondary
	Learned   []Learned
	RouteLink int32 // default-route link
	HasV6Def  bool  // an IPv6 default route exists
}

// Resolver is the composed content; Dropped counts left-out IPv6 link-local servers.
type Resolver struct {
	Servers []netip.Addr
	Search  []string
	Dropped int
}

// Compose orders the servers: override, else blocker, else custom, else the learned servers of
// the default-route link then the other uplinks by metric; IPv4 first.
func Compose(in ResolverIn) Resolver {
	var out Resolver
	src := in.Override
	switch {
	case len(src) > 0:
	case in.Blocker.IsValid():
		src = []netip.Addr{in.Blocker}
	case len(in.Custom) > 0:
		src = in.Custom
	default:
		src = learned(in)
	}
	var v4, v6 []netip.Addr
	for _, a := range src {
		switch {
		case !a.IsValid():
		case a.Is4() || a.Is4In6():
			v4 = appendNew(v4, a.Unmap())
		case a.IsLinkLocalUnicast():
			out.Dropped++
		case in.HasV6Def || a.IsLoopback():
			v6 = appendNew(v6, a)
		}
	}
	out.Servers = append(v4, v6...)
	if len(out.Servers) > MaxServers {
		out.Servers = out.Servers[:MaxServers]
	}
	out.Search = search(in)
	return out
}

func learned(in ResolverIn) []netip.Addr {
	ls := append([]Learned(nil), in.Learned...)
	sort.SliceStable(ls, func(i, j int) bool {
		if (ls[i].Link == in.RouteLink) != (ls[j].Link == in.RouteLink) {
			return ls[i].Link == in.RouteLink
		}
		return ls[i].Metric < ls[j].Metric
	})
	var out []netip.Addr
	for _, l := range ls {
		out = append(out, l.Servers...)
	}
	return out
}

func search(in ResolverIn) []string {
	var out []string
	n := 0
	for _, l := range in.Learned {
		if l.Link != in.RouteLink {
			continue
		}
		for _, d := range l.Search {
			if !domain(d) || len(out) == MaxSearch || n+len(d)+1 > MaxSearchLen {
				continue
			}
			out = append(out, d)
			n += len(d) + 1
		}
	}
	return out
}

// domain accepts a DNS name of letters, digits, '-', '_' and dots (no spaces, no line breaks:
// the file must stay one entry per line, O-F04-389).
func domain(d string) bool {
	if d == "" || len(d) > 253 {
		return false
	}
	for _, c := range d {
		ok := c == '.' || c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !ok {
			return false
		}
	}
	return true
}

func appendNew(s []netip.Addr, a netip.Addr) []netip.Addr {
	for _, x := range s {
		if x == a {
			return s
		}
	}
	return append(s, a)
}

// Bytes is the resolv.conf content.
func (r Resolver) Bytes() []byte {
	var b bytes.Buffer
	b.WriteString("# written by nmb netd\n")
	for _, s := range r.Servers {
		b.WriteString("nameserver " + s.String() + "\n")
	}
	if len(r.Search) > 0 {
		b.WriteString("search " + strings.Join(r.Search, " ") + "\n")
	}
	return b.Bytes()
}

// ResolverWriter is ResolverSet (F-04d 4.1.6).
type ResolverWriter interface {
	ResolverSet(content []byte) error
}

// Composer is the one writer of the box's resolver (N01-R06): it writes only when the bytes
// differ from the last written.
type Composer struct {
	W    ResolverWriter
	last []byte
}

// Apply composes and writes when the content changed; changed says whether it wrote.
func (c *Composer) Apply(in ResolverIn) (changed bool, err error) {
	b := Compose(in).Bytes()
	if c.last != nil && bytes.Equal(b, c.last) {
		return false, nil
	}
	if err := c.W.ResolverSet(b); err != nil {
		return false, err
	}
	c.last = b
	return true, nil
}
