package wire

// body is what the decoders of both routes share: the scanner over the request body, the
// scratch memory of one row, where each list starts, and the counts of the validating pass.
type body struct {
	gen   uint64 // counts the bodies this decoder was given; an iterator belongs to one of them
	sc    scanner
	opt   Options
	stats Stats

	span      [NumKinds]int // position of each list's "[", 0 when the body has none
	vals      [MaxFields]Value
	buf       []byte // the texts of the row in vals
	corrField int    // the member a correction names, as an index of the speed row
	room      [scratchBytes]byte

	head    [numHeadFields]Value
	isp     [NumISPFields]Value
	hbuf    []byte
	hroom   [headBytes]byte
	present uint64 // top-level members met
	flags   [numFlags]bool
	uid     [maxUIDBytes + 1]byte
	uidLen  int
	uidOK   bool

	diag    DiagState
	diagTS  int64
	diagPos int // position of diagnostics.markdown
	diagLen int // its length in the body, quotes included
}

// Stats counts what the validating pass left out, for the server's log line and upload record
// (brief S-13 5.2: "the field name counted").
type Stats struct {
	Elements [NumKinds]int            // elements of each list
	Skipped  [NumKinds]int            // of them, rows that are not stored
	Failed   [NumKinds][MaxFields]int // per member: values that did not fit and read as NULL
	Head     [numHeadFields]int       // the same for the body's own members
	ISP      [NumISPFields]int        // and for the members of isp
}

// parse is the validating pass over a whole body by the table of its members.
func (b *body) parse(data []byte, tab []field, opt Options) Refusal {
	if opt.NowMs <= 0 {
		return RefInternal
	}
	if len(data) == 0 {
		return RefEmptyBody
	}
	if len(data) > opt.Limits.Body {
		return RefBodyTooLarge
	}
	b.sc.b, b.opt = data, opt
	b.buf, b.hbuf = b.room[:0], b.hroom[:0]
	b.sc.ws()
	if b.sc.peek() != '{' {
		return b.notAnObject()
	}
	if r := b.top(tab); r != RefNone {
		return r
	}
	return b.end()
}

// future reports whether a time is more than FutureMs ahead of the server's clock. NowMs is
// above 0 and v is not negative, so the subtraction cannot overflow (an addition could).
func (b *body) future(v int64) bool {
	return v > b.opt.NowMs && v-b.opt.NowMs > FutureMs
}

// end: only white space may follow the body's value.
func (b *body) end() Refusal {
	b.sc.ws()
	if b.sc.i != len(b.sc.b) {
		return RefInvalidJSON
	}
	return RefNone
}

// notAnObject tells a well-formed value of another type from bytes that are no JSON.
func (b *body) notAnObject() Refusal {
	if r := b.sc.skip(1, skipDepth); r != RefNone {
		return r
	}
	if r := b.end(); r != RefNone {
		return r
	}
	return RefNotObject
}

// top reads the body object, member by member.
func (b *body) top(tab []field) Refusal {
	var o objState
	if r := b.sc.open(&o, 1); r != RefNone {
		return r
	}
	for {
		done, r := b.sc.member(&o)
		if done || r != RefNone {
			b.present = o.seen
			return r
		}
		if r := b.topMember(tab, &o); r != RefNone {
			return r
		}
	}
}

func (b *body) topMember(tab []field, o *objState) Refusal {
	b.sc.work += int64(len(tab))
	idx := lookup(tab, b.sc.name[:b.sc.nameLen])
	if idx < 0 {
		return b.sc.unknown(o, skipDepth)
	}
	if r := o.mark(idx); r != RefNone {
		return r
	}
	f := &tab[idx]
	switch f.typ {
	case tList:
		return b.list(f)
	case tISP:
		return b.ispObject()
	case tDiag:
		return b.diagnostics()
	case tFlag:
		return b.flag(f.sub)
	case tUID:
		return b.boxUID()
	}
	v, buf, failed, r := b.sc.value(f, 1, b.hbuf)
	b.head[idx], b.hbuf = v, buf
	if failed {
		b.stats.Head[idx]++
	}
	return r
}

// has says whether the body carried the top-level member idx.
func (b *body) has(idx int) bool { return b.present&(1<<uint(idx)) != 0 }

// flag: only the JSON value true is consent (rule value.flag).
func (b *body) flag(n int) Refusal {
	if b.sc.peek() == 't' {
		r := b.sc.word("true")
		b.flags[n] = r == RefNone
		return r
	}
	return b.sc.skip(2, skipDepth)
}

// boxUID: a JSON string that passes the strict rule; anything else makes the body invalid
// (checked after the whole body was scanned).
func (b *body) boxUID() Refusal {
	if b.sc.peek() != '"' {
		return b.sc.skip(2, skipDepth)
	}
	out := textOut{dst: b.uid[:0], left: len(b.uid)}
	if r := b.sc.str(&out); r != RefNone {
		return r
	}
	b.uidLen = len(out.dst)
	b.uidOK = !out.cut && BoxUIDValid(out.dst)
	return RefNone
}

// ispObject reads the object isp into b.isp.
func (b *body) ispObject() Refusal {
	if b.sc.peek() != '{' {
		return b.wrongShape()
	}
	buf, r := b.sc.object(ispFields, 2, b.isp[:], b.hbuf, b.stats.ISP[:])
	b.hbuf = buf
	return r
}

// wrongShape: a member that must be a list or an object holds something else. Bytes that are no
// JSON are refused as such first.
func (b *body) wrongShape() Refusal {
	if r := b.sc.skip(2, skipDepth); r != RefNone {
		return r
	}
	return RefShape
}

// object reads the object at the position into vals by its table; members the object does not
// have stay Null. failed counts, per member, the values that did not fit (nil: not counted).
func (sc *scanner) object(tab []field, level int, vals []Value, buf []byte, failed []int) ([]byte, Refusal) {
	for k := range vals {
		vals[k] = Value{}
	}
	var o objState
	if r := sc.open(&o, level); r != RefNone {
		return buf, r
	}
	for {
		done, r := sc.member(&o)
		if done || r != RefNone {
			return buf, r
		}
		if buf, r = sc.memberValue(tab, &o, vals, buf, failed); r != RefNone {
			return buf, r
		}
	}
}

func (sc *scanner) memberValue(tab []field, o *objState, vals []Value, buf []byte, failed []int) ([]byte, Refusal) {
	sc.work += int64(len(tab))
	idx := lookup(tab, sc.name[:sc.nameLen])
	if idx < 0 {
		return buf, sc.unknown(o, skipDepth)
	}
	if r := o.mark(idx); r != RefNone {
		return buf, r
	}
	if tab[idx].typ == tRaw {
		vals[idx] = Value{Kind: rawKind}
		sc.rawPos = sc.i
		return buf, sc.skip(o.level+1, skipDepth)
	}
	v, buf, bad, r := sc.value(&tab[idx], o.level, buf)
	vals[idx] = v
	if bad && failed != nil {
		failed[idx]++
	}
	return buf, r
}
