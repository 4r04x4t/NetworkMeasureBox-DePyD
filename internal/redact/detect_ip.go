package redact

import (
	"bytes"
	"net/netip"
)

// findAddrs finds IPv4 and IPv6 addresses in every textual form and masks those inside a
// registered address or prefix of a kind the profile masks (4.6: a registration always wins;
// every other address is kept). In profile llm an IPv6 address whose identifier is a modified
// EUI-64 gets the MAC pseudonym (4.5).
func findAddrs(spans []span, r []byte, addrs []addrNeedle, p Profile) []span {
	for i := 0; i < len(r); i++ {
		c := r[i]
		if !isHexDigit(c) && c != ':' || (i > 0 && isAddrNeighbour(r[i-1])) {
			continue
		}
		a, end, ok := addrAt(r, i)
		if !ok {
			continue
		}
		if s, ok := addrSpan(a, i, end, addrs, p); ok {
			spans = append(spans, s)
		}
		i = end - 1
	}
	return spans
}

func isAddrNeighbour(c byte) bool { return isWordChar(c) || c == '.' || c == ':' || c == '-' }

func isAddrChar(c byte) bool { return isHexDigit(c) || c == ':' || c == '.' }

// addrAt parses an address starting at i and returns it and the end of its text (a zone and a
// prefix length included).
func addrAt(r []byte, i int) (netip.Addr, int, bool) {
	a, tok, ok := parseAddrToken(r[i:run(r, i, isAddrChar)])
	if !ok {
		return netip.Addr{}, 0, false
	}
	end := i + len(tok)
	if a.Is6() && end < len(r) && r[end] == '%' {
		end = run(r, end+1, isNameChar)
	}
	if end+1 < len(r) && r[end] == '/' && isDigit(r[end+1]) {
		end = run(r, end+1, isDigit)
	}
	if end < len(r) && isWordChar(r[end]) {
		return netip.Addr{}, 0, false
	}
	return a, end, true
}

// parseAddrToken parses a run of address characters as IPv6, or its part before a ':' as IPv4
// (a port); trailing '.' and ':' are not part of it. It returns the bytes used.
func parseAddrToken(tok []byte) (netip.Addr, []byte, bool) {
	for len(tok) > 0 && (tok[len(tok)-1] == '.' || tok[len(tok)-1] == ':') && !bytes.HasSuffix(tok, []byte("::")) {
		tok = tok[:len(tok)-1]
	}
	if b, ok := parseIPv6(tok); ok {
		return netip.AddrFrom16(b), tok, true
	}
	v4 := trimDot(tok[:indexOr(tok, ':')])
	if bytes.IndexByte(v4, '.') <= 0 {
		return netip.Addr{}, nil, false
	}
	b4, ok := parseIPv4(v4)
	return netip.AddrFrom4(b4), v4, ok
}

func indexOr(b []byte, c byte) int {
	if i := bytes.IndexByte(b, c); i >= 0 {
		return i
	}
	return len(b)
}

func trimDot(b []byte) []byte { return bytes.TrimRight(b, ".") }

func addrSpan(a netip.Addr, start, end int, addrs []addrNeedle, p Profile) (span, bool) {
	a = a.Unmap()
	best := span{}
	for _, n := range addrs {
		if n.prefix.Contains(a) && p.Masks(n.kind) && (best.kind == 0 || n.kind < best.kind) {
			best = span{start: start, end: end, kind: n.kind, needle: n.key + 1}
		}
	}
	if best.kind != 0 {
		return best, true
	}
	if p.treats(KindMAC) != pseudonym || !a.Is6() {
		return span{}, false
	}
	b := a.As16()
	if b[11] != 0xff || b[12] != 0xfe {
		return span{}, false
	}
	mac := uint64(b[8]^0x02)<<40 | uint64(b[9])<<32 | uint64(b[10])<<24 |
		uint64(b[13])<<16 | uint64(b[14])<<8 | uint64(b[15])
	if !deviceMAC(mac) {
		return span{}, false
	}
	s := span{start: start, end: end, kind: KindMAC, rep: repEUI, mac: mac}
	copy(s.prefix[:], b[:8])
	return s, true
}

// parseIPv4 parses a dotted quad of decimal octets.
func parseIPv4(b []byte) ([4]byte, bool) {
	var out [4]byte
	part, digits, val := 0, 0, 0
	for _, c := range b {
		switch {
		case isDigit(c):
			val = val*10 + int(c-'0')
			digits++
			if digits > 3 || val > 255 {
				return out, false
			}
		case c == '.' && digits > 0 && part < 3:
			out[part] = byte(val) // #nosec G115 -- val is at most 255, checked above
			part, digits, val = part+1, 0, 0
		default:
			return out, false
		}
	}
	if part != 3 || digits == 0 {
		return out, false
	}
	out[3] = byte(val) // #nosec G115 -- val is at most 255, checked above
	return out, true
}
