package wire

import "unicode/utf8"

// textOut takes the characters of one string. With dst nil and left 0 the string is only checked.
type textOut struct {
	dst   []byte
	left  int  // bytes that may still be kept
	cut   bool // a character did not fit; nothing is kept after it
	clean bool // the text rule: a control character other than LF and TAB becomes U+FFFD
}

// isControl is the text rule's set: C0 without TAB and LF, DEL, and C1.
func isControl(r rune) bool {
	if r < 0x20 {
		return r != '\t' && r != '\n'
	}
	return r >= 0x7f && r <= 0x9f
}

// put keeps one character when it fits whole (a text is cut at a UTF-8 boundary).
func (o *textOut) put(r rune) {
	if o.clean && isControl(r) {
		r = utf8.RuneError
	}
	n := utf8.RuneLen(r)
	if o.cut || n < 0 || n > o.left {
		o.cut = true
		return
	}
	o.dst = utf8.AppendRune(o.dst, r)
	o.left -= n
}

// putPlain keeps a run of printable ASCII bytes.
func (o *textOut) putPlain(run []byte) {
	if o.cut {
		return
	}
	if len(run) > o.left {
		run = run[:o.left]
		o.cut = true
	}
	o.dst = append(o.dst, run...)
	o.left -= len(run)
}

// plainRun is the length of the run of bytes at the start of b that stand for themselves in a
// string: printable ASCII other than the quote and the backslash.
func plainRun(b []byte) int {
	n := 0
	for n < len(b) && b[n] >= 0x20 && b[n] < 0x7f && b[n] != '"' && b[n] != '\\' {
		n++
	}
	return n
}

// str reads the string at the position (rule scan.string): escapes are decoded, a surrogate
// escape without its partner becomes U+FFFD, a byte that starts no valid UTF-8 sequence becomes
// U+FFFD by itself, a raw control character refuses the body.
func (sc *scanner) str(out *textOut) Refusal {
	if !sc.take('"') {
		return RefInvalidJSON
	}
	for sc.i < len(sc.b) {
		sc.work++
		if n := plainRun(sc.b[sc.i:]); n > 0 {
			out.putPlain(sc.b[sc.i : sc.i+n])
			sc.i += n
			sc.work += int64(n)
			continue
		}
		c := sc.b[sc.i]
		switch {
		case c == '"':
			sc.i++
			return RefNone
		case c < 0x20:
			return RefInvalidJSON
		case c == '\\':
			r, ok := sc.escape()
			if !ok {
				return RefInvalidJSON
			}
			out.put(r)
		default: // DEL or the start of a multi-byte sequence
			r, size := utf8.DecodeRune(sc.b[sc.i:])
			sc.i += size
			out.put(r)
		}
	}
	return RefInvalidJSON // the closing quote is missing
}

// escape decodes the escape at the position (a backslash).
func (sc *scanner) escape() (rune, bool) {
	if sc.i+1 >= len(sc.b) {
		return 0, false
	}
	c := sc.b[sc.i+1]
	sc.i += 2
	switch c {
	case '"', '\\', '/':
		return rune(c), true
	case 'b':
		return '\b', true
	case 'f':
		return '\f', true
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case 'u':
		return sc.unicodeEscape()
	}
	return 0, false
}

const (
	surrHigh = 0xd800
	surrLow  = 0xdc00
	surrEnd  = 0xe000
)

// unicodeEscape decodes the four hex digits after "\u", and the second half of a surrogate pair
// when it follows at once. A lone half is U+FFFD and whatever follows is read on its own.
func (sc *scanner) unicodeEscape() (rune, bool) {
	r, ok := sc.hex4()
	if !ok {
		return 0, false
	}
	if r < surrHigh || r >= surrEnd {
		return r, true
	}
	if r >= surrLow || sc.i+1 >= len(sc.b) || sc.b[sc.i] != '\\' || sc.b[sc.i+1] != 'u' {
		return utf8.RuneError, true
	}
	save := sc.i
	sc.i += 2
	lo, ok := sc.hex4()
	if !ok || lo < surrLow || lo >= surrEnd {
		sc.i = save
		return utf8.RuneError, true
	}
	return 0x10000 + (r-surrHigh)<<10 + (lo - surrLow), true
}

// hex4 reads four hex digits of either case.
func (sc *scanner) hex4() (rune, bool) {
	if len(sc.b)-sc.i < 4 {
		return 0, false
	}
	var r rune
	for _, c := range sc.b[sc.i : sc.i+4] {
		d, ok := hexDigit(c)
		if !ok {
			return 0, false
		}
		r = r<<4 | d
	}
	sc.i += 4
	return r, true
}

func hexDigit(c byte) (rune, bool) {
	switch {
	case c >= '0' && c <= '9':
		return rune(c - '0'), true
	case c >= 'a' && c <= 'f':
		return rune(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return rune(c-'A') + 10, true
	}
	return 0, false
}
