package redact

import "bytes"

const (
	ipv6Groups  = 8
	maxGroupHex = 4
)

// parseIPv6 parses an IPv6 address in any textual form (compressed or not, any case, an
// embedded IPv4 address at the end), without a zone; hand-written so the scan allocates nothing.
func parseIPv6(b []byte) ([16]byte, bool) {
	var out [16]byte
	head, tail, ok := splitCompressed(b)
	if !ok {
		return out, false
	}
	hn, ok1 := parseGroups(head, out[:], 0, tail == nil)
	if !ok1 {
		return out, false
	}
	if tail == nil {
		return out, hn == ipv6Groups
	}
	var t [16]byte
	tn, ok2 := parseGroups(tail, t[:], 0, true)
	if !ok2 || hn+tn > ipv6Groups-1 {
		return out, false
	}
	copy(out[16-2*tn:], t[:2*tn])
	return out, true
}

// splitCompressed splits at "::"; tail is nil when there is none.
func splitCompressed(b []byte) ([]byte, []byte, bool) {
	i := bytes.Index(b, []byte("::"))
	if i < 0 {
		return b, nil, len(b) > 0
	}
	tail := b[i+2:]
	if bytes.Contains(tail, []byte("::")) {
		return nil, nil, false
	}
	if tail == nil {
		tail = []byte{}
	}
	return b[:i], tail, true
}

// parseGroups parses colon-separated groups into out from group g; the last group may be an
// IPv4 address when last is true. It returns the number of 16-bit groups written.
func parseGroups(b []byte, out []byte, g int, last bool) (int, bool) {
	if len(b) == 0 {
		return 0, true
	}
	for len(b) > 0 {
		end := indexOr(b, ':')
		grp := b[:end]
		if end == len(b) && last && bytes.IndexByte(grp, '.') >= 0 {
			v4, ok := parseIPv4(grp)
			if !ok || leadingZeroOctet(grp) || g+2 > ipv6Groups {
				return 0, false
			}
			copy(out[2*g:], v4[:])
			return g + 2, true
		}
		v, ok := hexGroup(grp)
		if !ok || g >= ipv6Groups {
			return 0, false
		}
		out[2*g], out[2*g+1] = byte(v>>8), byte(v) // #nosec G115 -- v is a 16-bit group
		g++
		if end == len(b) {
			break
		}
		b = b[end+1:]
		if len(b) == 0 {
			return 0, false
		}
	}
	return g, true
}

func hexGroup(g []byte) (uint64, bool) {
	if len(g) == 0 || len(g) > maxGroupHex {
		return 0, false
	}
	var v uint64
	for _, c := range g {
		if !isHexDigit(c) {
			return 0, false
		}
		v = v<<4 | hexVal(c)
	}
	return v, true
}

// leadingZeroOctet reports whether a dotted quad has an octet with a leading zero ("00", "01"):
// net/netip refuses those inside an IPv6 address, and so does parseIPv6.
func leadingZeroOctet(b []byte) bool {
	for i := 0; i+1 < len(b); i++ {
		if b[i] == '0' && isDigit(b[i+1]) && (i == 0 || b[i-1] == '.') {
			return true
		}
	}
	return false
}
