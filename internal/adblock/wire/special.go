//go:build !router

package wire

import (
	"strconv"
	"strings"

	"github.com/miekg/dns"
)

// LocalZones are RFC 6303 4.1-4.6's zones and home.arpa (RFC 8375): never sent to a remote
// upstream, answered as empty zones (brief N-12 4.4.1 step 1, N12-R6).
var LocalZones = func() []string {
	z := []string{"10.in-addr.arpa.", "168.192.in-addr.arpa.", "0.in-addr.arpa.", "127.in-addr.arpa.", "254.169.in-addr.arpa.",
		"2.0.192.in-addr.arpa.", "100.51.198.in-addr.arpa.", "113.0.203.in-addr.arpa.", "255.255.255.255.in-addr.arpa.",
		strings.Repeat("0.", 32) + "ip6.arpa.", "1." + strings.Repeat("0.", 31) + "ip6.arpa.",
		"d.f.ip6.arpa.", "8.e.f.ip6.arpa.", "9.e.f.ip6.arpa.", "a.e.f.ip6.arpa.", "b.e.f.ip6.arpa.", "8.b.d.0.1.0.0.2.ip6.arpa.", "home.arpa."}
	for i := 16; i <= 31; i++ {
		z = append(z, strconv.Itoa(i)+".172.in-addr.arpa.")
	}
	return z
}()

// SpecialRules switch the local answers off (brief N-12 B1: local_zones, local_zones_off,
// plain_names_local).
type SpecialRules struct {
	ZonesOff   bool
	ZoneOff    map[string]bool
	PlainNames bool // single-label A, AAAA and ANY answered locally
}

// Special answers special-use names and local zones; false: the name goes on.
func Special(q Query, sr SpecialRules) (*dns.Msg, bool) {
	n := q.Name
	switch {
	case n == "localhost." || strings.HasSuffix(n, ".localhost."):
		return Loopback(q), true
	case n == "invalid." || strings.HasSuffix(n, ".invalid."), n == "local." || strings.HasSuffix(n, ".local."):
		r := Reply(q, dns.RcodeNameError, 0)
		r.Authoritative = true
		return r, true
	}
	if z := zoneOf(n); z != "" && !sr.ZonesOff && !sr.ZoneOff[z] {
		return emptyZone(q, z), true
	}
	if sr.PlainNames && dns.CountLabel(n) == 1 && (q.Type == dns.TypeA || q.Type == dns.TypeAAAA || q.Type == dns.TypeANY) {
		return Reply(q, dns.RcodeNameError, 0), true // not authoritative, no SOA: not cached by clients
	}
	return nil, false
}

func zoneOf(n string) string {
	for _, z := range LocalZones {
		if n == z || strings.HasSuffix(n, "."+z) {
			return z
		}
	}
	return ""
}

// emptyZone is RFC 6303 3: at the apex SOA and NS, other types NODATA with the SOA; below the
// apex NXDOMAIN with AA and the SOA.
func emptyZone(q Query, z string) *dns.Msg {
	soa := &dns.SOA{Hdr: hdr(z, dns.TypeSOA, 10800), Ns: z, Mbox: "nobody.invalid.", Serial: 1, Refresh: 3600, Retry: 1200,
		Expire: 604800, Minttl: 10800}
	r := Reply(q, dns.RcodeSuccess, 0)
	r.Authoritative = true
	switch {
	case q.Name != z:
		r.Rcode = dns.RcodeNameError
		r.Ns = []dns.RR{soa}
	case q.Type == dns.TypeSOA:
		r.Answer = []dns.RR{soa}
	case q.Type == dns.TypeNS:
		r.Answer = []dns.RR{&dns.NS{Hdr: hdr(z, dns.TypeNS, 10800), Ns: z}}
	default:
		r.Ns = []dns.RR{soa}
	}
	return r
}
