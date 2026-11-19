package redact

import "bytes"

// Written forms of a MAC address (4.5).
const (
	macColonLen  = 17 // aa:bb:cc:dd:ee:ff or with '-'
	macDottedLen = 14 // aabb.ccdd.eeff
)

// findMACs gives every unicast MAC of a device its pseudonym (profile llm, 4.5); group
// addresses and the all-zero address are kept.
func findMACs(spans []span, r []byte) []span {
	for i := 0; i < len(r); i++ {
		if !isHexDigit(r[i]) || (i > 0 && isWordChar(r[i-1])) {
			continue
		}
		a, n, ok := macAt(r, i)
		if !ok {
			continue
		}
		if deviceMAC(a) {
			spans = append(spans, span{start: i, end: i + n, kind: KindMAC, rep: repMAC, mac: a})
		}
		i += n - 1
	}
	return spans
}

// deviceMAC: not a group address (I/G bit) and not all zero.
func deviceMAC(a uint64) bool { return a != 0 && (a>>40)&0x01 == 0 }

// macAt parses a MAC at r[i:], bounded: no word character after it, and no further group of the
// same separator on either side.
func macAt(r []byte, i int) (uint64, int, bool) {
	if a, ok := parseMACColon(r[i:min(len(r), i+macColonLen)]); ok {
		sep := r[i+2]
		if bounded(r, i, i+macColonLen, sep) {
			return a, macColonLen, true
		}
	}
	if a, ok := parseMACDotted(r[i:min(len(r), i+macDottedLen)]); ok && bounded(r, i, i+macDottedLen, '.') {
		return a, macDottedLen, true
	}
	return 0, 0, false
}

func bounded(r []byte, start, end int, sep byte) bool {
	if start > 0 && r[start-1] == sep {
		return false
	}
	if end < len(r) && (isWordChar(r[end]) || (r[end] == sep && end+1 < len(r) && isHexDigit(r[end+1]))) {
		return false
	}
	return true
}

func parseMACColon(b []byte) (uint64, bool) {
	if len(b) != macColonLen || (b[2] != ':' && b[2] != '-') {
		return 0, false
	}
	var a uint64
	for k := 0; k < 6; k++ {
		o := b[3*k : 3*k+2]
		if !isHexDigit(o[0]) || !isHexDigit(o[1]) || (k < 5 && b[3*k+2] != b[2]) {
			return 0, false
		}
		a = a<<8 | hexVal(o[0])<<4 | hexVal(o[1])
	}
	return a, true
}

func parseMACDotted(b []byte) (uint64, bool) {
	if len(b) != macDottedLen || b[4] != '.' || b[9] != '.' {
		return 0, false
	}
	var a uint64
	for k := 0; k < 3; k++ {
		for _, c := range b[5*k : 5*k+4] {
			if !isHexDigit(c) {
				return 0, false
			}
			a = a<<4 | hexVal(c)
		}
	}
	return a, true
}

// parseMACText parses a whole value as a MAC in one of the forms of 4.5.
func parseMACText(v []byte) (uint64, bool) {
	v = bytes.TrimSpace(v)
	if a, ok := parseMACColon(v); ok {
		return a, true
	}
	return parseMACDotted(v)
}
