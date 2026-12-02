package wire

// Lists and their rows. The validating pass and the iterators read a row with the same function,
// so what the first accepted the second reads the same way.

// list is the validating pass over one list member.
func (b *body) list(f *field) Refusal {
	kind := f.sub
	if f.nullOK && b.sc.peek() == 'n' {
		return b.sc.word("null")
	}
	if b.sc.peek() != '[' {
		return b.wrongShape()
	}
	b.span[kind] = b.sc.i
	b.sc.i++
	more := false
	for {
		done, r := b.sc.element(&more)
		if done || r != RefNone {
			return r
		}
		if b.stats.Elements[kind]++; b.stats.Elements[kind] > b.opt.Limits.Rows[kind] {
			return tooMany(kind)
		}
		kept, r := b.row(kind, &b.stats)
		if r != RefNone {
			return r
		}
		if !kept {
			b.stats.Skipped[kind]++
		}
	}
}

func tooMany(kind int) Refusal {
	if kind == KindResult {
		return RefTooManyResults
	}
	return RefTooManyRows
}

// row reads the element at the position into b.vals. kept is false for an element that is not
// stored: one that is no object, or a row its rule leaves out. st is nil outside the validating
// pass.
func (b *body) row(kind int, st *Stats) (kept bool, r Refusal) {
	if b.sc.peek() != '{' {
		return false, b.sc.skip(knownDepth, skipDepth)
	}
	tab := rowFields(kind)
	var failed []int
	if st != nil {
		failed = st.Failed[kind][:]
	}
	b.buf, r = b.sc.object(tab, knownDepth, b.vals[:len(tab)], b.room[:0], failed)
	if r != RefNone {
		return false, r
	}
	return b.rowRule(kind, failed), RefNone
}

// rowRule applies what a table cannot say (rules row.* of spec/api/collector.json).
func (b *body) rowRule(kind int, failed []int) bool {
	switch kind {
	case KindSpeed:
		b.distrustFuture(SpTS, failed)
		return b.vals[SpID].Kind == Int
	case KindEvent:
		b.distrustFuture(EvTS, failed)
		return b.vals[EvID].Kind == Int
	case KindPing:
		return b.pingRule(failed)
	case KindCorrection:
		return b.correctionRule(failed)
	}
	return b.vals[reID].Kind == Int
}

// distrustFuture makes a time more than FutureMs ahead of the server's clock NULL.
func (b *body) distrustFuture(idx int, failed []int) {
	if b.vals[idx].Kind == Int && b.future(b.vals[idx].I) {
		b.vals[idx] = Value{}
		count(failed, idx)
	}
}

func count(failed []int, idx int) {
	if failed != nil {
		failed[idx]++
	}
}

// pingRule: a ping hour needs a whole hour that is not in the future and a target; more lost
// than sent is no count of lost pings.
func (b *body) pingRule(failed []int) bool {
	hour, target := b.vals[PhHour], b.vals[PhTarget]
	if hour.Kind != Int || hour.I%hourMs != 0 || b.future(hour.I) {
		return false
	}
	if target.Kind != Text || len(target.B) == 0 {
		return false
	}
	sent, lost := b.vals[PhSent], b.vals[PhLost]
	if sent.Kind == Int && lost.Kind == Int && lost.I > sent.I {
		b.vals[PhLost] = Value{}
		count(failed, PhLost)
	}
	return true
}

// correctionRule: a correction needs the id of a row and the name of a correctable member; its
// value is then read by that member's type. On return b.corrField is the member's index and
// b.vals[coValue] the value to store.
func (b *body) correctionRule(failed []int) bool {
	name := b.vals[coField]
	if b.vals[coID].Kind != Int || name.Kind != Text {
		return false
	}
	b.sc.work += int64(len(speedFields))
	idx := lookup(speedFields, name.B)
	if idx < 0 || idx == SpID || idx == SpTS {
		return false
	}
	v, keep, bad := b.correctionValue(&speedFields[idx], b.vals[coValue])
	if bad {
		count(failed, coValue)
	}
	b.corrField, b.vals[coValue] = idx, v
	return keep
}

// correctionValue reads corrections[].value (rules correction.*). A correction overwrites a
// stored measurement, so only two things set NULL: the box asking for it (null, or no value
// member) and a number outside the column's range, which a fresh upload would store as NULL
// too. Everything else that does not fit leaves the correction out. keep is false when it is
// left out; bad is true when a number was there and reads as NULL.
func (b *body) correctionValue(f *field, raw Value) (v Value, keep, bad bool) {
	if raw.Kind != rawKind {
		return Value{}, true, false // no value member: NULL, as null
	}
	save := b.sc.i
	b.sc.i = b.sc.rawPos
	switch c := b.sc.peek(); {
	case c == 'n':
		keep = true
	case c == '"' && isNumberType(f.typ):
		v, keep, bad = b.numberText(f)
	default:
		v, keep, bad = b.plainValue(f)
	}
	b.sc.i = save
	return v, keep, bad
}

func isNumberType(t ftype) bool { return t == tInt || t == tReal }

// plainValue reads a string for a text, code or address column, or a number for any column.
// Everything that fails leaves the correction out (true, false, an array, an object, a
// non-finite token, a number over 40 bytes, a text that is no code or address), except a number
// that was read and is outside the range of a number column: that sets NULL.
func (b *body) plainValue(f *field) (v Value, keep, bad bool) {
	start := b.sc.i
	v, b.buf, bad, _ = b.sc.value(f, knownDepth, b.buf)
	if !bad {
		return v, true, false
	}
	tok := b.sc.b[start:b.sc.i]
	outOfRange := isNumberType(f.typ) && len(tok) <= maxNumberBytes && isDigit(tok[len(tok)-1])
	return Value{}, outOfRange, outOfRange
}

// numberText reads a number that came as text, as a Python box sends it ("11.0"). Text that is
// no number, or is longer than a number text may be, leaves the correction out.
func (b *body) numberText(f *field) (v Value, keep, bad bool) {
	out := textOut{dst: b.buf, left: maxNumberBytes}
	if r := b.sc.str(&out); r != RefNone {
		return Value{}, false, false
	}
	text := out.dst[len(b.buf):]
	if out.cut || !isDecimalText(text) {
		return Value{}, false, false
	}
	v, _, bad = fromNumber(f, text, b.buf)
	return v, true, bad
}

// listIter walks one list of a body that passed the validating pass.
type listIter struct {
	b    *body
	kind int
	pos  int
	gen  uint64 // the body the iterator was made for
	seen int    // elements passed, stored or not
	more bool
	done bool
	end  bool // the list's closing bracket was reached
}

func (b *body) iter(kind int) listIter {
	if b.sc.b == nil || b.span[kind] < 1 { // no body, or no such list
		return listIter{b: b, kind: kind, gen: b.gen, done: true, end: true}
	}
	return listIter{b: b, kind: kind, gen: b.gen, pos: b.span[kind] + 1}
}

// next reads the next stored row into b.vals; false at the end of the list, and for good once
// the decoder was given another body.
func (it *listIter) next() bool {
	for !it.done && it.gen == it.b.gen {
		sc := &it.b.sc
		sc.i = it.pos
		done, r := sc.element(&it.more)
		if done || r != RefNone {
			it.end = done && r == RefNone
			break
		}
		it.seen++
		kept, r := it.b.row(it.kind, nil)
		it.pos = sc.i
		if r != RefNone {
			break
		}
		if kept {
			return true
		}
	}
	it.done = true
	return false
}

// complete reports whether the iterator walked its whole list: it reached the closing bracket
// and passed as many elements as the validating pass counted. It is false before the end, and
// stays false when the walk stopped early, which can only happen when the body's bytes were
// changed after Parse or the decoder was given another body meanwhile.
func (it *listIter) complete() bool {
	return it.end && it.gen == it.b.gen && it.seen == it.b.stats.Elements[it.kind]
}
