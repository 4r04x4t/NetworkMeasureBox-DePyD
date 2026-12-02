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
	if b.vals[idx].Kind == Int && b.vals[idx].I > b.opt.NowMs+FutureMs {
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
	if hour.Kind != Int || hour.I%hourMs != 0 || hour.I > b.opt.NowMs+FutureMs {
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

// correctionValue reads corrections[].value (rules correction.*). keep is false when the
// correction is left out; bad is true when a value was there and reads as NULL.
func (b *body) correctionValue(f *field, raw Value) (v Value, keep, bad bool) {
	if raw.Kind != rawKind {
		return Value{}, true, false // no value member: NULL, as null
	}
	save := b.sc.i
	b.sc.i = b.sc.rawPos
	if b.sc.peek() == '"' && (f.typ == tInt || f.typ == tReal) {
		v, keep, bad = b.numberText(f)
	} else {
		v, b.buf, bad, _ = b.sc.value(f, knownDepth, b.buf)
		keep = !bad || (f.typ != tCode && f.typ != tIP)
	}
	b.sc.i = save
	return v, keep, bad && keep
}

// numberText reads a number that came as text, as a Python box sends it ("11.0"). Text that is
// no number leaves the correction out; it is never stored as NULL.
func (b *body) numberText(f *field) (v Value, keep, bad bool) {
	out := textOut{dst: b.buf, left: maxNumberBytes + 1}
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
	more bool
	done bool
}

func (b *body) iter(kind int) listIter {
	if b.sc.b == nil || b.span[kind] < 1 { // no body, or no such list (a list never starts a body)
		return listIter{done: true}
	}
	return listIter{b: b, kind: kind, pos: b.span[kind] + 1}
}

// next reads the next stored row into b.vals; false at the end of the list.
func (it *listIter) next() bool {
	for !it.done {
		sc := &it.b.sc
		sc.i = it.pos
		done, r := sc.element(&it.more)
		if done || r != RefNone {
			break
		}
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
