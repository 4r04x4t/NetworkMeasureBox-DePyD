//go:build !router

// Package wire is the DNS blocker's message layer (brief N-12 4.2, 4.4, N12-R2, N12-R3): a strict
// reader of client queries on the raw bytes before the codec, and the answers the blocker makes.
// It is the only importer of github.com/miekg/dns (v1.1.73, used as the codec only).
package wire

import (
	"encoding/binary"
	"strings"

	"github.com/miekg/dns"
)

// Limits and sizes.
const (
	MaxUDP     = 4096 // a client datagram read; larger ones are dropped
	ownUDPSize = 1232 // DNS Flag Day 2020
	minUDP     = 512
)

// Verdict says what to do with a datagram that is not a usable query.
type Verdict int

// Verdicts of Read.
const (
	OK     Verdict = iota
	Drop           // no answer (junk, an answer, two questions, a bad name)
	Answer         // answer with Query.Rcode (NOTIMP, FORMERR, BADVERS, REFUSED)
)

// Query is a checked client query.
type Query struct {
	Msg   *dns.Msg
	Name  string // lower case, fully qualified
	Type  uint16
	EDNS  bool
	DO    bool
	Size  int // the answer size for this client (N12-R3)
	Rcode int // with Answer
}

// Read checks raw as brief N-12 4.2 says, in its order.
func Read(raw []byte) (Query, Verdict) {
	if len(raw) < 17 || raw[2]&0x80 != 0 || binary.BigEndian.Uint16(raw[4:6]) != 1 {
		return Query{}, Drop
	}
	end, ok := strictName(raw)
	if !ok || len(raw) < end+4 {
		return Query{}, Drop
	}
	m := new(dns.Msg)
	if (raw[2]>>3)&0x0f != 0 {
		return refuse(raw, dns.RcodeNotImplemented)
	}
	if err := m.Unpack(raw); err != nil {
		return refuse(raw, dns.RcodeFormatError)
	}
	q := Query{Msg: m, Name: strings.ToLower(m.Question[0].Name), Type: m.Question[0].Qtype, Size: minUDP}
	if v, ok := q.edns(); !ok {
		return v, Answer
	}
	if m.Question[0].Qclass != dns.ClassINET {
		q.Rcode = dns.RcodeRefused
		return q, Answer
	}
	return q, OK
}

// edns reads the OPT record: at most one, only in the additional section, version 0.
func (q *Query) edns() (Query, bool) {
	m := q.Msg
	for _, rr := range append(append([]dns.RR(nil), m.Answer...), m.Ns...) {
		if rr.Header().Rrtype == dns.TypeOPT {
			q.Rcode = dns.RcodeFormatError
			return *q, false
		}
	}
	var opt *dns.OPT
	for _, rr := range m.Extra {
		if o, ok := rr.(*dns.OPT); ok {
			if opt != nil {
				q.Rcode = dns.RcodeFormatError
				return *q, false
			}
			opt = o
		}
	}
	if opt == nil {
		return *q, true
	}
	q.EDNS, q.DO = true, opt.Do()
	q.Size = max(minUDP, min(int(opt.UDPSize()), ownUDPSize))
	if opt.Version() != 0 {
		q.Rcode = dns.RcodeBadVers
		return *q, false
	}
	return *q, true
}

// refuse answers with rcode when the header and the question are readable; else drop.
func refuse(raw []byte, rcode int) (Query, Verdict) {
	m := new(dns.Msg)
	if err := m.Unpack(raw); err != nil || len(m.Question) != 1 {
		m = &dns.Msg{MsgHdr: dns.MsgHdr{Id: binary.BigEndian.Uint16(raw[0:2]), RecursionDesired: raw[2]&1 != 0}}
	}
	return Query{Msg: m, Size: minUDP, Rcode: rcode}, Answer
}

// strictName checks the question's name at offset 12: labels of 1..63 bytes of 0x21..0x7e but
// '.', no compression pointer, at most 255 bytes; it returns the offset after the name.
func strictName(raw []byte) (int, bool) {
	i := 12
	for i < len(raw) {
		n := int(raw[i])
		switch {
		case n == 0:
			return i + 1, i+1-12 <= 255
		case n > 63 || i+1+n > len(raw):
			return 0, false
		}
		for _, c := range raw[i+1 : i+1+n] {
			if c < 0x21 || c > 0x7e || c == '.' {
				return 0, false
			}
		}
		i += 1 + n
	}
	return 0, false
}
