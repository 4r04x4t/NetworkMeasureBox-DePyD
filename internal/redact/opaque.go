package redact

import "bytes"

// opaqueByte stands, in the text the structural rules read, for every byte of a marker or MAC
// pseudonym this package writes. It is a control character: sanitized text never holds one, no
// needle holds one, and it is in no character class of any rule. So the text of a marker is
// never a name or part of one, never a delimiter, a token shape, an address or a word character;
// a value that runs up to white space still runs through it (masking never stops at a marker).
const opaqueByte = 0x1f

// nextUnit returns the bounds of the first unit of t at or after from. A unit is a marker of
// 4.2 or a bracketed MAC form of 4.5, brackets included and nothing else: the vendor prefix
// before "[MAC-n]" is ordinary text for every rule. Opacity keeps marker text from creating a
// match; it never hides other text from a rule (input may hold marker text nobody wrote).
func nextUnit(t []byte, from int) (int, int, bool) {
	for from < len(t) {
		i := bytes.IndexByte(t[from:], '[')
		if i < 0 {
			break
		}
		i += from
		if end, ok := markerAt(t, i); ok {
			return i, end, true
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
