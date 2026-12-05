package wire

// The scanner: strict RFC 8259 plus the three tokens NaN, Infinity and -Infinity that a Python
// box can send (brief S-13 5.2; rules scan.* of spec/api/collector.json). It works on the body in
// memory, keeps a position and fixed-size state, and never reads past the body.

// unknownNames are the names of the members of one object that the decoder does not know, kept
// so that a second member of the same name refuses the body (rule scan.duplicate).
type unknownNames struct {
	n    int
	size [maxUnknown]int
	name [maxUnknown][maxNameBytes]byte
}

type scanner struct {
	b       []byte
	i       int
	name    [maxNameBytes]byte // the member name read last, decoded
	nameLen int
	// work counts what the scanner did: one for each byte it stepped over or compared and for
	// each token, member and element. It is the measure of the time bound (doc.go): the tests
	// and the fuzz targets hold it under a fixed multiple of the body's length.
	work   int64
	rawPos int                     // where the value of the object's tRaw member starts
	unk    [maxLevels]unknownNames // by nesting level; the body object is level 1
}

// objState is one object being read.
type objState struct {
	level int
	seen  uint64 // known members met, by their index in the table
	more  bool   // a member was read already
}

// ws skips white space: space, TAB, LF and CR, nothing else.
func (sc *scanner) ws() {
	for sc.i < len(sc.b) {
		switch sc.b[sc.i] {
		case ' ', '\t', '\n', '\r':
			sc.i++
			sc.work++
		default:
			return
		}
	}
}

// peek is the byte at the position, 0 at the end of the body (a NUL byte is no token either).
func (sc *scanner) peek() byte {
	if sc.i < len(sc.b) {
		return sc.b[sc.i]
	}
	return 0
}

// take consumes c when it is the next byte.
func (sc *scanner) take(c byte) bool {
	if sc.i < len(sc.b) && sc.b[sc.i] == c {
		sc.i++
		return true
	}
	return false
}

// word consumes the literal w, byte for byte.
func (sc *scanner) word(w string) Refusal {
	sc.work += int64(len(w))
	if len(sc.b)-sc.i < len(w) || string(sc.b[sc.i:sc.i+len(w)]) != w {
		return RefInvalidJSON
	}
	sc.i += len(w)
	return RefNone
}

// open consumes the "{" of an object at the given level.
func (sc *scanner) open(o *objState, level int) Refusal {
	if level >= maxLevels {
		return RefDepth
	}
	if !sc.take('{') {
		return RefInvalidJSON
	}
	*o = objState{level: level}
	sc.unk[level].n = 0
	return RefNone
}

// member reads up to the next member's value: the name is in sc.name and the position is the
// first byte of the value. done is true at the "}" that ends the object.
func (sc *scanner) member(o *objState) (done bool, r Refusal) {
	sc.work++
	sc.ws()
	if o.more {
		if sc.take('}') {
			return true, RefNone
		}
		if !sc.take(',') {
			return false, RefInvalidJSON
		}
		sc.ws()
	} else if sc.take('}') {
		return true, RefNone
	}
	o.more = true
	if r := sc.readName(); r != RefNone {
		return false, r
	}
	sc.ws()
	if !sc.take(':') {
		return false, RefInvalidJSON
	}
	sc.ws()
	return false, RefNone
}

// element reads up to the next element of an array whose "[" was consumed. done is true at the
// "]" that ends it.
func (sc *scanner) element(more *bool) (done bool, r Refusal) {
	sc.work++
	sc.ws()
	if *more {
		if sc.take(']') {
			return true, RefNone
		}
		if !sc.take(',') {
			return false, RefInvalidJSON
		}
		sc.ws()
	} else if sc.take(']') {
		return true, RefNone
	}
	*more = true
	return false, RefNone
}

// readName decodes a member name into sc.name; a name over maxNameBytes refuses the body.
func (sc *scanner) readName() Refusal {
	out := textOut{dst: sc.name[:0], left: maxNameBytes}
	if r := sc.str(&out); r != RefNone {
		return r
	}
	if out.cut {
		return RefNameTooLong
	}
	sc.nameLen = len(out.dst)
	return RefNone
}

// mark notes the known member idx; a second one of the same name refuses the body.
func (o *objState) mark(idx int) Refusal {
	bit := uint64(1) << uint(idx&63)
	if o.seen&bit != 0 {
		return RefDuplicate
	}
	o.seen |= bit
	return RefNone
}

// unknown handles a member the decoder does not know: its name must be new in this object, and
// its value is skipped within left more levels of nesting.
func (sc *scanner) unknown(o *objState, left int) Refusal {
	t := &sc.unk[o.level]
	name := sc.name[:sc.nameLen]
	sc.work += int64(t.n)
	for k := 0; k < t.n; k++ {
		if t.size[k] != len(name) {
			continue
		}
		sc.work += int64(len(name))
		if string(t.name[k][:len(name)]) == string(name) {
			return RefDuplicate
		}
	}
	if t.n == maxUnknown {
		return RefTooManyUnknown
	}
	t.size[t.n] = copy(t.name[t.n][:], name)
	t.n++
	return sc.skip(o.level+1, left)
}

// skip reads over one value of any type. A container it opens is at the given level and may hold
// left-1 further levels; every object in it is checked for duplicate names like any other.
func (sc *scanner) skip(level, left int) Refusal {
	sc.work++
	switch sc.peek() {
	case '{':
		return sc.skipObject(level, left)
	case '[':
		return sc.skipArray(level, left)
	case '"':
		return sc.str(&textOut{})
	case 't':
		return sc.word("true")
	case 'f':
		return sc.word("false")
	case 'n':
		return sc.word("null")
	}
	_, r := sc.number()
	return r
}

func (sc *scanner) skipObject(level, left int) Refusal {
	if left <= 0 {
		return RefDepth
	}
	var o objState
	if r := sc.open(&o, level); r != RefNone {
		return r
	}
	for {
		done, r := sc.member(&o)
		if done || r != RefNone {
			return r
		}
		if r := sc.unknown(&o, left-1); r != RefNone {
			return r
		}
	}
}

func (sc *scanner) skipArray(level, left int) Refusal {
	if left <= 0 || level >= maxLevels {
		return RefDepth
	}
	sc.i++ // the "["
	more := false
	for {
		done, r := sc.element(&more)
		if done || r != RefNone {
			return r
		}
		if r := sc.skip(level+1, left-1); r != RefNone {
			return r
		}
	}
}

// numTok is a number token: its bytes are b[start:end].
type numTok struct {
	start, end int
	nonFinite  bool // NaN, Infinity or -Infinity
}

// number reads a number by the grammar of RFC 8259, or one of the three non-finite tokens.
func (sc *scanner) number() (numTok, Refusal) {
	t := numTok{start: sc.i}
	neg := sc.take('-')
	c := sc.peek()
	switch {
	case c == 'I':
		t.nonFinite = true
		r := sc.word("Infinity")
		t.end = sc.i
		return t, r
	case c == 'N' && !neg:
		t.nonFinite = true
		r := sc.word("NaN")
		t.end = sc.i
		return t, r
	case c == '0':
		sc.i++
	case c >= '1' && c <= '9':
		sc.digits()
	default:
		return t, RefInvalidJSON
	}
	r := sc.fractionAndExponent()
	t.end = sc.i
	return t, r
}

// digits consumes decimal digits and returns how many.
func (sc *scanner) digits() int {
	start := sc.i
	for sc.i < len(sc.b) && sc.b[sc.i] >= '0' && sc.b[sc.i] <= '9' {
		sc.i++
	}
	sc.work += int64(sc.i-start) + 1
	return sc.i - start
}

func (sc *scanner) fractionAndExponent() Refusal {
	if sc.take('.') && sc.digits() == 0 {
		return RefInvalidJSON
	}
	if c := sc.peek(); c != 'e' && c != 'E' {
		return RefNone
	}
	sc.i++
	if !sc.take('+') {
		sc.take('-')
	}
	if sc.digits() == 0 {
		return RefInvalidJSON
	}
	return RefNone
}
