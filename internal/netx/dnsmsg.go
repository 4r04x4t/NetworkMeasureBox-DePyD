package netx

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"strings"
)

// A small DNS stub for the router build (package RTPARITY): one question of type A or AAAA,
// class IN, recursion desired, over UDP (RFC 1035 4.1). Go's own resolver costs about 150 KB of
// the router's nmbd; this is the part LibreSpeed and iPerf3 server names need.

// DNS record types (RFC 1035 3.2.2, RFC 3596 2.1).
const (
	TypeA    uint16 = 1
	TypeAAAA uint16 = 28
)

const (
	dnsHeaderLen = 12
	dnsMaxName   = 253 // RFC 1035 2.3.4, without the root's dot
	dnsMaxLabel  = 63
	dnsMaxAddrs  = 16
	dnsClassIN   = 1
	dnsFlagQR    = 0x8000
	dnsFlagTC    = 0x0200
	dnsFlagRD    = 0x0100
	dnsRcodeMask = 0x000f
)

// ErrDNS is every refusal of a name or an answer.
var ErrDNS = errors.New("netx: dns")

// BuildQuery is the query message for host (a name of letters, digits, '-', '_' and dots).
func BuildQuery(id uint16, host string, qtype uint16) ([]byte, error) {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > dnsMaxName {
		return nil, ErrDNS
	}
	b := make([]byte, dnsHeaderLen, dnsHeaderLen+len(host)+6)
	binary.BigEndian.PutUint16(b[0:], id)
	binary.BigEndian.PutUint16(b[2:], dnsFlagRD)
	binary.BigEndian.PutUint16(b[4:], 1)
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > dnsMaxLabel || !hostLabel(label) {
			return nil, ErrDNS
		}
		b = append(b, byte(len(label))) // #nosec G115 -- at most 63, checked above
		b = append(b, label...)
	}
	b = binary.BigEndian.AppendUint16(append(b, 0), qtype)
	b = binary.BigEndian.AppendUint16(b, dnsClassIN)
	return b, nil
}

func hostLabel(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i] | 0x20
		if !(c >= 'a' && c <= 'z' || s[i] >= '0' && s[i] <= '9' || s[i] == '-' || s[i] == '_') {
			return false
		}
	}
	return true
}

// ParseAnswer reads the addresses of type qtype from the answer to query q: the same id, a
// response with no error and not truncated, the question echoed; every length is checked
// against the message. At most 16 addresses.
func ParseAnswer(q, msg []byte, qtype uint16) ([]netip.Addr, error) {
	if len(msg) < len(q) || len(q) < dnsHeaderLen {
		return nil, ErrDNS
	}
	flags := binary.BigEndian.Uint16(msg[2:])
	if binary.BigEndian.Uint16(msg) != binary.BigEndian.Uint16(q) || flags&dnsFlagQR == 0 ||
		flags&dnsFlagTC != 0 || flags&dnsRcodeMask != 0 || binary.BigEndian.Uint16(msg[4:]) != 1 ||
		!strings.EqualFold(string(msg[dnsHeaderLen:len(q)]), string(q[dnsHeaderLen:])) {
		return nil, ErrDNS
	}
	n, off := int(binary.BigEndian.Uint16(msg[6:])), len(q)
	var out []netip.Addr
	for i := 0; i < n && len(out) < dnsMaxAddrs; i++ {
		var ok bool
		if off, ok = skipName(msg, off); !ok || off+10 > len(msg) {
			return nil, ErrDNS
		}
		typ, class := binary.BigEndian.Uint16(msg[off:]), binary.BigEndian.Uint16(msg[off+2:])
		rdlen := int(binary.BigEndian.Uint16(msg[off+8:]))
		off += 10
		if off+rdlen > len(msg) {
			return nil, ErrDNS
		}
		if a, ok := netip.AddrFromSlice(msg[off : off+rdlen]); ok && typ == qtype && class == dnsClassIN &&
			(qtype == TypeA) == (rdlen == 4) {
			out = append(out, a.Unmap())
		}
		off += rdlen
	}
	if len(out) == 0 {
		return nil, ErrDNS
	}
	return out, nil
}

// skipName is the offset after the name at off (labels, or a compression pointer that ends it).
func skipName(msg []byte, off int) (int, bool) {
	for range dnsMaxName {
		if off >= len(msg) {
			return 0, false
		}
		l := int(msg[off])
		switch {
		case l == 0:
			return off + 1, true
		case l&0xc0 == 0xc0:
			return off + 2, off+2 <= len(msg)
		case l > dnsMaxLabel:
			return 0, false
		}
		off += 1 + l
	}
	return 0, false
}
