package redact

import "bytes"

// opaqueByte stands, in the text the structural rules read, for every byte of a marker or MAC
// pseudonym this package writes. It is a control character: sanitized text never holds one, no
// needle holds one, and it is in no character class of any rule. So the text of a marker is
// never a name or part of one, never a delimiter, a token shape, an address or a word character;
// a value that runs up to white space still runs through it (masking never stops at a marker).
const opaqueByte = 0x1f

const vendorLen = len("00:00:5e") // the clear prefix of a universal MAC's pseudonym (4.5)

// nextUnit returns the bounds of the first unit of t at or after from. A unit is a marker of
// 4.2, a bracketed MAC form of 4.5, or "xx:xx:xx:[MAC-n]" as one piece: the vendor prefix
// belongs to the pseudonym, so it forms no "name:" pair with the text before it.
func nextUnit(t []byte, from int) (int, int, bool) {
	for from < len(t) {
		i := bytes.IndexByte(t[from:], '[')
		if i < 0 {
			break
		}
		i += from
		if end, ok := markerAt(t, i); ok {
			return unitStart(t, i), end, true
		}
		from = i + 1
	}
	return 0, 0, false
}

// markerAt reports whether a marker starts at the '[' at i, and where it ends.
func markerAt(t []byte, i int) (int, bool) {
	if i+1 >= len(t) || (t[i+1] != 'R' && t[i+1] != 'M' && !isLowerHex(t[i+1])) {
		return 0, false
	}
	j := bytes.IndexByte(t[i:min(len(t), i+maxMarker)], ']')
	if j < 0 || !isMarkerText(t[i:i+j+1]) {
		return 0, false
	}
	return i + j + 1, true
}

// unitStart moves the start of "[MAC-n]" at i back over the vendor prefix appendMAC writes.
func unitStart(t []byte, i int) int {
	lo := i - vendorLen - 1
	if lo < 0 || t[i-1] != ':' || !isVendor(t[lo:i-1]) || !bytes.HasPrefix(t[i:], []byte("[MAC-")) || !isDigit(t[i+len("[MAC-")]) {
		return i
	}
	if lo > 0 && isWordChar(t[lo-1]) {
		return i // the MAC rule starts no address inside a word, so this prefix is other text
	}
	return lo
}

func isLowerHex(c byte) bool { return isDigit(c) || (c >= 'a' && c <= 'f') }

// viewOf returns t as the structural rules read it: every unit filled with opaqueByte. Text
// without a unit is returned as it is (no copy).
func (e *stream) viewOf(t []byte) []byte {
	lo, hi, ok := nextUnit(t, 0)
	if !ok {
		return t
	}
	e.view = append(e.view[:0], t...)
	for ok {
		for i := lo; i < hi; i++ {
			e.view[i] = opaqueByte
		}
		lo, hi, ok = nextUnit(t, hi)
	}
	return e.view
}
