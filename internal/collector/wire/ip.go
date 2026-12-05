package wire

import "net/netip"

// Address literals (rule value.ip), read without allocating. The grammar is the one of the
// standard library's netip.ParseAddr without zones; FuzzAddress holds the two together.

// appendAddress appends the address in text to buf in its canonical form (IPv4 dotted quad,
// IPv6 by RFC 5952); ok is false when text is no address literal.
func appendAddress(buf, text []byte) (out []byte, ok bool) {
	if v4, ok := parseIPv4(text); ok {
		return netip.AddrFrom4(v4).AppendTo(buf), true
	}
	if v6, ok := parseIPv6(text); ok {
		return netip.AddrFrom16(v6).AppendTo(buf), true
	}
	return buf, false
}

// parseIPv4: four decimal numbers 0..255 with dots between, no leading zero, nothing else.
func parseIPv4(t []byte) (a [4]byte, ok bool) {
	for k := 0; k < 4; k++ {
		if k > 0 {
			if len(t) == 0 || t[0] != '.' {
				return a, false
			}
			t = t[1:]
		}
		n := digitRun(t)
		if n == 0 || n > 3 || (n > 1 && t[0] == '0') {
			return a, false
		}
		v := 0
		for _, c := range t[:n] {
			v = v*10 + int(c-'0')
		}
		if v > 255 {
			return a, false
		}
		a[k] = byte(v)
		t = t[n:]
	}
	return a, len(t) == 0
}

// v6state is an IPv6 literal being read: groups written so far and where "::" stood.
type v6state struct {
	a        [16]byte
	n        int // bytes written
	ellipsis int // position of "::" in a, -1 when there is none
}

// parseIPv6: up to eight groups of one to four hex digits with colons between, "::" once for
// one or more groups of zeros, and optionally an IPv4 dotted quad as the last 32 bits.
func parseIPv6(t []byte) (a [16]byte, ok bool) {
	st := v6state{ellipsis: -1}
	if len(t) >= 2 && t[0] == ':' && t[1] == ':' {
		st.ellipsis = 0
		t = t[2:]
	}
	for len(t) > 0 && st.n < 16 {
		rest, ok := st.group(t)
		if !ok {
			return a, false
		}
		if t, ok = st.separator(rest); !ok {
			return a, false
		}
	}
	if len(t) != 0 {
		return a, false
	}
	return st.expand()
}

// group reads one group of hex digits, or the IPv4 tail, and returns what follows it.
func (st *v6state) group(t []byte) (rest []byte, ok bool) {
	v, n := 0, 0
	for n < len(t) && n < 4 {
		d, isHex := hexDigit(t[n])
		if !isHex {
			break
		}
		v = v<<4 | int(d)
		n++
	}
	if n < len(t) && t[n] == '.' {
		v4, ok := parseIPv4(t)
		if !ok || st.n > 12 {
			return nil, false
		}
		copy(st.a[st.n:], v4[:])
		st.n += 4
		return nil, true
	}
	if n == 0 {
		return nil, false
	}
	st.a[st.n], st.a[st.n+1] = byte(v>>8), byte(v)
	st.n += 2
	return t[n:], true
}

// separator reads the colon after a group, or the "::" there.
func (st *v6state) separator(t []byte) (rest []byte, ok bool) {
	if len(t) == 0 {
		return t, true
	}
	if t[0] != ':' || len(t) == 1 {
		return nil, false
	}
	if t[1] != ':' {
		return t[1:], true
	}
	if st.ellipsis >= 0 {
		return nil, false
	}
	st.ellipsis = st.n
	return t[2:], true
}

// expand puts the zeros of "::" in place. Without "::" all 16 bytes must be there; with it at
// least one group must be missing.
func (st *v6state) expand() (a [16]byte, ok bool) {
	if st.n == 16 {
		return st.a, st.ellipsis < 0
	}
	if st.ellipsis < 0 {
		return a, false
	}
	copy(a[:st.ellipsis], st.a[:st.ellipsis])
	tail := st.n - st.ellipsis
	copy(a[16-tail:], st.a[st.ellipsis:st.n])
	return a, true
}
