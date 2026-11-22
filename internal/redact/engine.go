package redact

import (
	"bytes"
	"net/netip"
)

// Scan window of brief 4.11 and the segment size of the engine.
const (
	ScanWindow = 4 << 10  // the look-back kept around a cut inside a long line
	minSegment = 64 << 10 // the longest line scanned as one region
)

// stream is the scan engine shared by Scrub and Writer, so both give the same output for every
// way of splitting the input (5.3 point 3). Input is sanitized text. Lines up to the segment
// size are scanned whole; a longer line is cut, with the window before the cut scanned again as
// context and no cut inside a match. The output of a line is a fixed point: a later Scrub of
// it changes nothing (settle in rescan.go; the text around a block is joined first, holdBack).
type stream struct {
	s       *Scrubber
	profile Profile
	spans   []span
	out     []byte // settle: the region as it would be emitted
	view    []byte // viewOf: the text with its markers made opaque
	macs    *macTable
	discard []byte // the label of the open block in discard mode
	hold    []byte // the output line before the open block, with the block's marker: written when the block ends
	holdBOL bool   // hold starts a line
	holds   int    // how often the output line in hold was held (maxHolds)
	clip    int    // clipped: where the new text of the region scanAfter reads starts
	extra   []span // endLine: what the END line's own context masks after it, as offsets of the joined region
	tail    bool   // a match ran up to a cut: drop to the end of its token (fails closed)
	// mute: a value ran up to a cut, and its rule runs further than its token (span.until): to
	// white space or to the line feed. The line is read on as always, with every state it
	// leads to, but nothing is written until that end: a later pass over the output would mask
	// up to it, and what a rule finds on the way is found as before.
	mute until
	// dropLine: the block's marker is written and its line cannot be held (holdBack), so the
	// marker stands for everything from the BEGIN line to the end of the line the END line
	// stands on: the text after the END line is dropped up to the line feed.
	dropLine bool
	// dropped: the output ends in a marker: a match ran up to the region's end, or the input
	// after it is dropped (tail, dropLine, a muted value). A match that begins before the next
	// region and reaches into it is under that marker already: emit writes no second one beside it.
	dropped bool
	midLine bool // in[0] does not start a line (a Writer dropped the text before it)
	// outLine: the output written since the last line feed, at most its last window and the
	// marker that window begins in (the rest of a marker is no marker: its ']' would end a name
	// that runs through the markers to the line's start); outMid: it does not start a line. A region after a cut, a block or
	// a dropped token is read with this text before it, as a later pass over the output reads
	// it (scanAfter).
	outLine []byte
	outMid  bool
	// outBroken: the output line from its start is not one run of name characters and brackets.
	// While it is, a name that reaches outLine's start starts the line, as a later pass reads it
	// (a header-like line, 4.1 point 2). A bracket that is no marker's counts as a run: the line
	// is then read as a header line, which masks more.
	outBroken bool
	ctx       []byte // scanAfter: outLine and the region
	// nl: within one process call, the first line feed of in at or after the position skipLine
	// last looked from (len(in): none), or -1. Each block on a dropped line ends skipLine once;
	// looking for the line's end again each time would cost the line's length per block.
	nl int
	// lsPos, ls: lineStart's last position and its line start (lsPos -1: none). bb: the walk
	// of blockBefore, the places it stood at in order (the last: where it goes on); bbOK: it
	// is for this process call and ended without an open block; bbNext: the buffer of the next.
	lsPos, ls  int
	bb, bbNext []int
	bbOK       bool
	carry      []span // carryFrom: spans after the last cut, for the region that starts there
}

func (e *stream) window() int { return ScanWindow + e.s.set.longest }

func (e *stream) segment() int { return max(minSegment, 4*e.window()) }

// process writes the scrubbed form of in[pos:] to dst as far as it can decide it, and returns
// dst and the position up to which in is written. in[:pos] is context already written.
func (e *stream) process(dst, in []byte, pos int, final bool) ([]byte, int) {
	e.nl, e.lsPos, e.bbOK = -1, -1, false // in is new: what was known of it is not
	for pos < len(in) {
		switch {
		case e.discard != nil, e.dropLine, e.tail:
			e.carry = e.carry[:0] // the next region does not start at the cut
		}
		switch {
		case e.discard != nil:
			n, done := e.skipDiscard(in[pos:], final)
			pos += n
			if !done {
				return dst, pos
			}
			e.blockBefore(in, pos)
		case e.dropLine:
			n, done := e.skipLine(in, pos, final)
			pos += n
			if !done {
				return dst, pos
			}
		case e.tail:
			n, done := skipToken(in[pos:])
			pos += n
			e.tail = !done
			if !done {
				return dst, pos
			}
		default:
			end, cut, ok := e.nextSegment(in, pos, final)
			if !ok {
				return dst, pos
			}
			if len(e.hold) > 0 {
				e.carry = e.carry[:0] // the held line is read whole
				dst, pos = e.scanHeld(dst, in, pos, end, cut)
			} else {
				dst, pos = e.scan(dst, in, pos, end, cut)
			}
		}
	}
	if final && len(e.hold) > 0 {
		dst = e.flushHeld(dst)
	}
	return dst, pos
}

// nextSegment finds the end of the next region: a whole line, the rest at the end of the input,
// or a cut of a line longer than the segment size.
func (e *stream) nextSegment(in []byte, pos int, final bool) (int, bool, bool) {
	seg := e.segment()
	rest := in[pos:]
	if nl := bytes.IndexByte(rest, '\n'); nl >= 0 && nl < seg {
		return pos + nl + 1, false, true
	}
	if len(rest) <= seg {
		return len(in), false, final
	}
	return pos + seg, true, true
}

// scan scrubs in[pos:end] with the context before pos on the same line, up to the window.
func (e *stream) scan(dst, in []byte, pos, end int, cut bool) ([]byte, int) {
	from, bol := e.context(in, pos)
	if from < pos && e.readRaw(in[from:end], pos-from, bol, len(e.outLine), true) {
		e.extra = e.carried(e.extra, len(e.outLine))
		return e.scanAfter(dst, in, pos, end, cut)
	}
	r := in[from:end]
	off := pos - from
	e.find(r, bol, e.carried(e.extra[:0], off))
	stop, far := len(r), untilToken
	if cut {
		stop, far = e.cutAt(len(r), off)
	}
	e.carryFrom(stop, cut)
	if off == 0 && e.holdBack(r, bol) {
		e.holds = 1
		return dst, from + stop
	}
	dst = e.emit(dst, r, off, stop)
	e.mute = max(e.mute, far) // from the next region on: this one wrote the value's marker
	return dst, from + stop
}

// context returns where the region of in[pos:] starts: at the line start before pos, or the
// window before pos on a longer line; and whether a line starts there.
func (e *stream) context(in []byte, pos int) (int, bool) {
	from := max(0, pos-e.window())
	if nl := bytes.LastIndexByte(in[from:pos], '\n'); nl >= 0 {
		from += nl + 1
	}
	if from > 0 {
		return from, in[from-1] == '\n'
	}
	return 0, !e.midLine
}

// maxHolds bounds how often one output line is held and read again: each block that begins on
// the END line of the one before adds its marker to the held line, and the whole line is read
// again when it ends. After maxHolds blocks the next block's marker stands for the rest of the
// output line (dropLine), so a line on which block follows block costs a bounded number of
// reads per byte (4.11).
const maxHolds = 4

// holdBack keeps a region that ends in an open block out of the output for now: the text before
// the block and the block's marker wait in e.hold for the text after the END line, which stands
// on the same line of the output. The held text is the region as it would be written, every
// match replaced: what a reading masked is never read as clear text again (endLine's spans come
// from another context than the line's own). scanHeld then reads the whole output line as one
// region, as a later pass over the output does, so it is a fixed point like any other line. A
// region with context before it (a cut long line) is not held, and none whose held text would
// pass the segment size: emit then writes the marker and the rest of the output line is dropped
// (dropLine).
func (e *stream) holdBack(r []byte, bol bool) bool {
	n := len(e.spans)
	if n == 0 || !e.spans[n-1].opens() {
		return false
	}
	s := &e.spans[n-1]
	first := e.macs.len()
	out := e.render(r) // ends in the block's marker: an open block reaches the region's end
	if len(out) > e.segment() {
		e.macs.truncate(first) // emit numbers them again
		return false
	}
	e.discard = append(e.discard[:0], r[s.labelStart:s.labelEnd]...)
	e.hold, e.out = out, e.hold[:0] // r may be the old e.hold: it is not read after this
	e.holdBOL = bol
	return true
}

// scanHeld scrubs the held text with in[pos:end], the text after the block on the END line, as
// one region, and writes all of it. If the two are longer than a segment (cut: the line does
// not even end within one), the held text is written alone and the text after the END line is
// dropped to the line feed: the block's marker stands for it. At most one segment is held.
// The text after the END line is also masked as the END line's own context masks it (endLine).
// A block that begins there is held again, up to maxHolds times for one output line.
func (e *stream) scanHeld(dst, in []byte, pos, end int, cut bool) ([]byte, int) {
	if cut || len(e.hold)+end-pos > e.segment() {
		e.dropLine = true
		return e.flushHeld(dst), pos
	}
	if e.endLine(in, pos, end) {
		return dst, pos
	}
	r := append(e.hold, in[pos:end]...)
	e.hold = r[:0]
	e.find(r, e.holdBOL, e.extra)
	if e.holds < maxHolds && e.holdBack(r, e.holdBOL) {
		e.holds++
		return dst, end
	}
	return e.emit(dst, r, 0, len(r)), end
}

// endLine reads in[pos:end], the text after an END line, with the END line before it as its
// context, as a stream without a held line reads it (f8d9099 read it so): a name or an open
// quote on the END line masks what follows. What that reading masks after pos is kept in
// e.extra for the joined region, which is then masked by both readings. A block that this
// reading leaves open from before pos (a BEGIN line on the END line) goes on as the open block:
// the result is true, the label is set, nothing is written and the held line stays held.
func (e *stream) endLine(in []byte, pos, end int) bool {
	from, bol := e.context(in, pos)
	off := pos - from
	if e.readRaw(in[from:end], off, bol, len(e.hold), false) {
		return false
	}
	for _, s := range e.spans {
		if s.opens() && s.start < off && s.end > off {
			e.discard = append(e.discard[:0], in[from+s.labelStart:from+s.labelEnd]...)
			break
		}
	}
	return true
}

// flushHeld writes the held text as a region of its own: nothing follows the block (the stream
// or the record ends), or what follows is dropped.
func (e *stream) flushHeld(dst []byte) []byte {
	r := e.hold
	e.hold = r[:0]
	e.find(r, e.holdBOL, nil)
	return e.emit(dst, r, 0, len(r))
}

// cutAt is the cut of a long line: the window before the region's end, moved past any match
// that crosses it; a match that reaches the region's end starts tail mode. Also returned: how
// far that match's rule runs (span.until), for e.mute.
func (e *stream) cutAt(n, off int) (int, until) {
	c := max(off+1, n-e.window())
	for _, s := range e.spans {
		if s.start < c && s.end > c {
			c = s.end
		}
	}
	if c == n && len(e.spans) > 0 {
		last := e.spans[len(e.spans)-1]
		e.tail = last.end == n && !last.open // an open block goes on in discard mode
		if e.tail {
			return c, last.until
		}
	}
	return c, untilToken
}

// emit writes r[off:stop] with the spans replaced. Nothing is written before the end of a muted
// value (quietTo). A span that begins there, or before off when the output ends in a marker
// (e.dropped), is under that marker and writes none; its effects stay. A second marker right
// beside it would be read by a later pass as one value with it (not a fixed point).
func (e *stream) emit(dst, r []byte, off, stop int) []byte {
	n0 := len(dst)
	quiet := e.quietTo(r, off, stop)
	at := off
	for i := range e.spans {
		s := &e.spans[i]
		if s.end <= off || s.start >= stop {
			continue
		}
		dst = appendFrom(dst, r, max(at, quiet), max(s.start, off))
		muted := quiet > off && s.start < quiet
		if !muted && (s.start >= off && !s.under || !e.dropped) {
			dst = e.write(dst, s)
		}
		if s.opens() {
			e.discard = append(e.discard[:0], r[s.labelStart:s.labelEnd]...)
			e.dropLine = true
		}
		at = min(s.end, stop)
	}
	// The output ends in a marker when the rest is dropped, or this region ends in a span, or
	// it wrote nothing after a muted value's marker; an empty region leaves it as it was.
	if stop > off {
		e.dropped = e.tail || e.dropLine || at == stop || quiet == stop
	}
	dst = appendFrom(dst, r, max(at, quiet), stop)
	e.noteOutput(dst[n0:])
	return dst
}

func appendFrom(dst, r []byte, from, to int) []byte {
	if from < to {
		dst = append(dst, r[from:to]...)
	}
	return dst
}

// quietTo returns where writing starts in r[off:stop]: at off, or, after a muted value, at the
// first white space or line feed outside every span that ends it (mute is over then), or not at
// all in this region. White space inside a span is no end: the span is under the value's marker
// and the text after it would stand right beside that marker.
func (e *stream) quietTo(r []byte, off, stop int) int {
	if e.mute == untilToken {
		return off
	}
	k := 0
	for i := off; i < stop; i++ {
		for k < len(e.spans) && e.spans[k].end <= i {
			k++
		}
		if k < len(e.spans) && e.spans[k].start <= i {
			i = e.spans[k].end - 1
			continue
		}
		if r[i] == '\n' || (e.mute == untilSpace && isSpace(r[i])) {
			e.mute = untilToken
			return i
		}
	}
	return stop
}

func (e *stream) write(dst []byte, s *span) []byte {
	switch s.rep {
	case repMAC:
		return appendMAC(dst, e.macs, s.mac, false)
	case repEUI:
		dst = netip.AddrFrom16(euiPrefix(s.prefix)).AppendTo(dst)
		return appendMAC(dst, e.macs, s.mac, true)
	}
	return append(dst, s.kind.Marker()...)
}

func euiPrefix(p [8]byte) [16]byte {
	var a [16]byte
	copy(a[:8], p[:])
	return a
}

// find collects the merged spans of region r; lineStart says whether r starts a line. A region
// without a match is read once; one with matches is settled (rescan.go). more are spans of r
// that another reading found (endLine): they are masked too, and settled with the others.
func (e *stream) find(r []byte, lineStart bool, more []span) {
	e.spans = e.detect(e.spans[:0], r, e.viewOf(r), lineStart)
	e.spans = dropProtected(e.spans, r)
	e.spans = e.clipped(merge(append(e.spans, more...)))
	if len(e.spans) > 0 {
		e.settle(r, lineStart)
	}
}

// detect appends the matches of every rule in a text: the needles over the text itself, every
// other rule over its view r, in which markers are opaque (opaque.go).
func (e *stream) detect(spans []span, text, r []byte, lineStart bool) []span {
	set, p := e.s.set, e.profile
	spans = findExact(spans, text, set.exact, p)
	spans = findFolded(spans, text, set.fold, p)
	spans = findStructural(spans, text, r, lineStart)
	if p.treats(KindMAC) == pseudonym {
		spans = findMACs(spans, r)
	}
	if len(set.addrs) > 0 || p.treats(KindMAC) == pseudonym {
		spans = findAddrs(spans, r, set.addrs, p)
	}
	return spans
}

// findStructural runs rules 2-7 of 4.4 (they apply in every profile).
func findStructural(spans []span, text, r []byte, lineStart bool) []span {
	spans = findBlocks(spans, text, r)
	spans = findUserinfo(spans, r)
	spans = findQuery(spans, r)
	spans = findBotPath(spans, r)
	spans = findPairs(spans, r, lineStart)
	spans = findShapes(spans, r)
	spans = findWireGuard(spans, r)
	return findEmails(spans, r)
}
