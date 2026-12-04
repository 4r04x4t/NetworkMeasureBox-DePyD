package wire

// Reading one member by its table entry (rules value.* of spec/api/collector.json). Every
// function returns the scratch buffer it appended to; failed is true when a value was there and
// did not fit the member's type or range, which makes the member NULL and is counted.

// valueWork is what converting one value counts for in scanner.work, over the bytes of its
// token: a number text or an address is at most 64 bytes long and is read a few times.
const valueWork = 8

// value reads the value at the position. Its own container, if it is one, is at level+1.
func (sc *scanner) value(f *field, level int, buf []byte) (v Value, out []byte, failed bool, r Refusal) {
	sc.work += valueWork
	switch sc.peek() {
	case '"':
		return sc.fromString(f, buf)
	case '{', '[':
		return Value{}, buf, true, sc.skip(level+1, skipDepth)
	case 'n':
		return Value{}, buf, false, sc.word("null")
	case 't':
		return boolValue(f, 1), buf, f.typ != tBool, sc.word("true")
	case 'f':
		return boolValue(f, 0), buf, f.typ != tBool, sc.word("false")
	}
	tok, r := sc.number()
	if r != RefNone {
		return Value{}, buf, false, r
	}
	if tok.nonFinite {
		return Value{}, buf, true, RefNone
	}
	v, out, failed = fromNumber(f, sc.b[tok.start:tok.end], buf)
	return v, out, failed, RefNone
}

// boolValue: a boolean is a value only where the member is one (rule value.boolean).
func boolValue(f *field, n int64) Value {
	if f.typ == tBool {
		return Value{Kind: Int, I: n}
	}
	return Value{}
}

// fromString reads a JSON string as the member's type. Text where a number or a boolean is
// expected is NULL (rule value.text_for_number).
func (sc *scanner) fromString(f *field, buf []byte) (Value, []byte, bool, Refusal) {
	limit := 0
	switch f.typ {
	case tText:
		limit = f.limit
	case tCode:
		limit = maxCodeBytes
	case tIP:
		limit = maxIPBytes
	default:
		return Value{}, buf, true, sc.str(&textOut{})
	}
	out := textOut{dst: buf, left: limit, clean: true}
	if r := sc.str(&out); r != RefNone {
		return Value{}, buf, false, r
	}
	text := out.dst[len(buf):]
	if f.typ == tText {
		return Value{Kind: Text, B: text}, out.dst, false, RefNone
	}
	if out.cut {
		return Value{}, buf, true, RefNone
	}
	if f.typ == tCode {
		if !codeKnown(f.codes, text) {
			return Value{}, buf, true, RefNone
		}
		return Value{Kind: Text, B: text}, out.dst, false, RefNone
	}
	v, grown, failed := addressText(text, buf)
	return v, grown, failed, RefNone
}

// addressText is a text that must be an address literal or empty (rule value.ip): IPv4 as a
// dotted quad without leading zeros, IPv6 in any valid form without a zone, kept in the form of
// RFC 5952. text may lie in the spare room of buf; it is read before buf is written.
func addressText(text, buf []byte) (Value, []byte, bool) {
	if len(text) == 0 {
		return Value{Kind: Text, B: text}, buf, false
	}
	out, ok := appendAddress(buf, text)
	if !ok {
		return Value{}, buf, true
	}
	return Value{Kind: Text, B: out[len(buf):]}, out, false
}

// intOf is the value of a number text in an integer member: cut toward zero and in the member's
// range; where the member wants a whole number (protocol), a fraction fails instead.
func intOf(f *field, tok []byte) (int64, bool) {
	n, ok := cutToInt(tok)
	if !ok || n < f.min || n > f.max || (f.whole && !isWhole(tok)) {
		return 0, false
	}
	return n, true
}

// fromNumber reads a finite number text as the member's type. Where text is expected the
// number's own text stands for it (rule value.number_for_text).
func fromNumber(f *field, tok, buf []byte) (Value, []byte, bool) {
	if len(tok) > maxNumberBytes {
		return Value{}, buf, true
	}
	switch f.typ {
	case tInt:
		n, ok := intOf(f, tok)
		if !ok {
			return Value{}, buf, true
		}
		return Value{Kind: Int, I: n}, buf, false
	case tReal:
		x, ok := realOf(tok)
		if !ok || x < 0 || x > f.fmax {
			return Value{}, buf, true
		}
		return Value{Kind: Real, F: x}, buf, false
	case tText:
		if len(tok) > f.limit {
			tok = tok[:f.limit]
		}
		out := append(buf, tok...)
		return Value{Kind: Text, B: out[len(buf):]}, out, false
	case tCode:
		if codeKnown(f.codes, tok) {
			out := append(buf, tok...)
			return Value{Kind: Text, B: out[len(buf):]}, out, false
		}
	}
	return Value{}, buf, true
}
