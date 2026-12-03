//go:build !router

package wire

import (
	"net"

	"github.com/miekg/dns"
)

// TTLs of the blocker's own answers (Python adblock.py@ad3758c:349).
const ownTTL = 300

// EDE codes (RFC 8914).
const (
	EDEBlocked = dns.ExtendedErrorCodeBlocked
	EDENetwork = dns.ExtendedErrorCodeNetworkError
)

// Reply is the frame of every answer: the client's ID and question bytes, RD and CD echoed,
// RA set, AD clear (N12-R2); an OPT record when the query had one.
func Reply(q Query, rcode int, ede uint16) *dns.Msg {
	r := new(dns.Msg)
	r.SetReply(q.Msg)
	r.Rcode = rcode
	r.RecursionAvailable = true
	r.AuthenticatedData = false
	r.CheckingDisabled = q.Msg.CheckingDisabled
	if q.EDNS {
		r.Extra = append(r.Extra, opt(q.DO, ede))
	}
	return r
}

func opt(do bool, ede uint16) *dns.OPT {
	o := &dns.OPT{Hdr: dns.RR_Header{Name: ".", Rrtype: dns.TypeOPT}}
	o.SetUDPSize(ownUDPSize)
	if do {
		o.SetDo()
	}
	if ede != 0 {
		o.Option = append(o.Option, &dns.EDNS0_EDE{InfoCode: ede})
	}
	return o
}

// Sinkhole is the blocked answer (brief N-12 4.4.2): null_ip mode A 0.0.0.0, AAAA ::, TTL 300,
// other types NODATA; nxdomain mode NXDOMAIN with AA. EDE 15 with EDNS.
func Sinkhole(q Query, nxdomain bool) *dns.Msg {
	if nxdomain {
		r := Reply(q, dns.RcodeNameError, EDEBlocked)
		r.Authoritative = true
		return r
	}
	r := Reply(q, dns.RcodeSuccess, EDEBlocked)
	name := q.Msg.Question[0].Name
	switch q.Type {
	case dns.TypeA:
		r.Answer = []dns.RR{&dns.A{Hdr: hdr(name, dns.TypeA, ownTTL), A: net.IPv4zero.To4()}}
	case dns.TypeAAAA:
		r.Answer = []dns.RR{&dns.AAAA{Hdr: hdr(name, dns.TypeAAAA, ownTTL), AAAA: net.IPv6zero}}
	}
	return r
}

// Loopback answers localhost names (RFC 6761 6.3).
func Loopback(q Query) *dns.Msg {
	r := Reply(q, dns.RcodeSuccess, 0)
	r.Authoritative = true
	name := q.Msg.Question[0].Name
	switch q.Type {
	case dns.TypeA:
		r.Answer = []dns.RR{&dns.A{Hdr: hdr(name, dns.TypeA, ownTTL), A: net.IPv4(127, 0, 0, 1).To4()}}
	case dns.TypeAAAA:
		r.Answer = []dns.RR{&dns.AAAA{Hdr: hdr(name, dns.TypeAAAA, ownTTL), AAAA: net.IPv6loopback}}
	}
	return r
}

func hdr(name string, t uint16, ttl uint32) dns.RR_Header {
	return dns.RR_Header{Name: name, Rrtype: t, Class: dns.ClassINET, Ttl: ttl}
}

// Pack sizes m for the client (N12-R3: TC=1 when larger; TCP: up to 65535) and packs it.
func Pack(m *dns.Msg, q Query, tcp bool) ([]byte, error) {
	if tcp {
		m.Truncate(dns.MaxMsgSize)
	} else {
		m.Truncate(q.Size)
	}
	return m.Pack()
}
