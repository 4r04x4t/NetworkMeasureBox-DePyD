//go:build !router

package serve

import (
	"net/netip"

	"github.com/miekg/dns"

	"nmb/internal/adblock/wire"
)

// Local DNS records (package G4a): the owner's names, each with its IPv4 and/or IPv6 addresses,
// answered with authority only to the owner's segments. A guest segment or any other source
// gets the name resolved as if no record existed (it goes on to the lists and the upstream), so
// a local name never leaks the owner's addresses to guests.

// RecordTTL is the answers' TTL (short: the owner may change a record at any time).
const RecordTTL = 60

// Records maps a lower-case name with its final dot to its addresses.
type Records map[string][]netip.Addr

// local answers q from the records; false: not a local name (or the source may not see it).
func (h *Handler) local(p *Policy, q wire.Query, from netip.Addr) (*dns.Msg, bool) {
	addrs, ok := p.Records[q.Name]
	if !ok || h.Owner == nil || !from.IsValid() || !h.Owner(from) {
		return nil, false
	}
	r := wire.Reply(q, dns.RcodeSuccess, 0)
	r.Authoritative = true
	for _, a := range addrs {
		switch {
		case a.Is4() && q.Type == dns.TypeA:
			r.Answer = append(r.Answer, &dns.A{Hdr: rrHdr(q.Name, dns.TypeA), A: a.AsSlice()})
		case a.Is6() && !a.Is4In6() && q.Type == dns.TypeAAAA:
			r.Answer = append(r.Answer, &dns.AAAA{Hdr: rrHdr(q.Name, dns.TypeAAAA), AAAA: a.AsSlice()})
		}
	}
	return r, true // another type: NODATA for a name that exists
}

func rrHdr(name string, t uint16) dns.RR_Header {
	return dns.RR_Header{Name: name, Rrtype: t, Class: dns.ClassINET, Ttl: RecordTTL}
}
