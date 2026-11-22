package redact

import "bytes"

// A region after a cut, a block that ended or a dropped token: read with the output written
// before it on its line, and with the input before it (the reading of f8d9099).

// scanAfter scrubs in[pos:end], a region with context before it on its line (after a cut, a
// block that ended or a dropped token), with the output already written on that line before it:
// a later pass over the output reads that text, markers and all, so the region is settled in it
// and its output is a fixed point. What the input before pos masks after pos (readRaw, the
// reading f8d9099 made) is in e.extra and masked too.
func (e *stream) scanAfter(dst, in []byte, pos, end int, cut bool) ([]byte, int) {
	r := append(append(e.ctx[:0], e.outLine...), in[pos:end]...)
	e.ctx = r
	off := len(e.outLine)
	e.clip = off
	e.find(r, !e.outMid || !e.outBroken, e.extra)
	e.clip = 0
	stop, far := len(r), untilToken
	if cut {
		stop, far = e.cutAt(len(r), off)
	}
	e.carryFrom(stop, cut)
	dst = e.emit(dst, r, off, stop)
	e.mute = max(e.mute, far)
	return dst, pos + stop - off
}

// carryFrom keeps the spans of a cut region that begin at or after its cut (e.carry, offsets
// from the cut): the next region, which starts at the cut, reads that text with less of the
// line before it and may not find them; a later pass over the shorter output may read it in one
// region with the whole line, as this region did. An open block is left to the next region.
func (e *stream) carryFrom(stop int, cut bool) {
	e.carry = e.carry[:0]
	if !cut {
		return
	}
	for _, s := range e.spans {
		if s.start >= stop && !s.opens() {
			s.start, s.end = s.start-stop, s.end-stop
			s.labelStart, s.labelEnd = s.labelStart-stop, s.labelEnd-stop
			e.carry = append(e.carry, s)
		}
	}
}

// carried appends e.carry to more, moved to a region whose cut-off text starts at off, and
// forgets it.
func (e *stream) carried(more []span, off int) []span {
	for _, s := range e.carry {
		s.start, s.end = s.start+off, s.end+off
		s.labelStart, s.labelEnd = s.labelStart+off, s.labelEnd+off
		more = append(more, s)
	}
	e.carry = e.carry[:0]
	return more
}

// readRaw reads region r, whose text from off on is new, with the input before off as its
// context (settled as a region is, or one detection only), and keeps in e.extra what it masks from off on, moved
// by shift - off. It reports false, and keeps nothing, when a block that this reading opens
// before off is still open at off: the caller then goes on with that block.
func (e *stream) readRaw(r []byte, off int, bol bool, shift int, settled bool) bool {
	if settled {
		e.find(r, bol, nil)
	} else {
		e.spans = e.detect(e.spans[:0], r, e.viewOf(r), bol)
		e.spans = merge(dropProtected(e.spans, r))
	}
	e.extra = e.extra[:0]
	shift -= off
	for _, s := range e.spans {
		if s.end <= off {
			continue
		}
		if s.opens() && s.start < off {
			e.extra = e.extra[:0]
			return false
		}
		if s.start < off && s.pseudonym() {
			s = span{start: s.start, end: s.end, kind: KindSecret} // the rest of an address is no address
		}
		s.under = s.start < off
		s.start = max(s.start, off) + shift
		s.end += shift
		s.labelStart += shift
		s.labelEnd += shift
		e.extra = append(e.extra, s)
	}
	return true
}

// noteOutput keeps the output line (outLine) up to date with b, the bytes just written.
func (e *stream) noteOutput(b []byte) {
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		e.outLine, e.outMid = append(e.outLine[:0], b[i+1:]...), false
		e.outBroken = !nameRun(b[i+1:])
	} else {
		e.outLine = append(e.outLine, b...)
		e.outBroken = e.outBroken || !nameRun(b)
	}
	k := len(e.outLine) - e.window()
	if k <= 0 {
		return
	}
	if insideMarker(e.outLine, k, k+1) {
		k = bytes.LastIndexByte(e.outLine[:k+1], '[') // the window does not begin inside a marker
	}
	e.outLine, e.outMid = e.outLine[:copy(e.outLine, e.outLine[k:])], true
}

// clipped cuts the spans to the text after e.clip, the output already written before a region
// that scanAfter reads (0: none). That text stands as it was written, so the region is settled
// with it as it is: a span in it is gone, one that begins in it begins at e.clip (under the
// marker the output ends in, if it ends in one). Otherwise settle would read a marker over text
// that the output holds clear, and a later pass reads that text.
func (e *stream) clipped(spans []span) []span {
	if e.clip == 0 {
		return spans
	}
	out := spans[:0]
	for _, s := range spans {
		if s.end <= e.clip {
			continue
		}
		if s.start < e.clip {
			if s.pseudonym() {
				s = span{start: s.start, end: s.end, kind: KindSecret, until: s.until}
			}
			s.start, s.under = e.clip, true
		}
		out = append(out, s)
	}
	return out
}

// nameRun reports whether every byte of b can stand in a name as the pairs rule reads it in the
// view (name characters, and the brackets of markers).
func nameRun(b []byte) bool {
	for _, c := range b {
		if !isNameChar(c) && c != '[' && c != ']' {
			return false
		}
	}
	return true
}
