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
	hold    []byte // the line before the open block, with the block's marker: written when the block ends
	holdBOL bool   // hold starts a line
	tail    bool   // a match ran up to a cut: drop to the end of its token (fails closed)
	// dropLine: the block's marker is written and its line cannot be held (holdBack), so the
	// marker stands for everything from the BEGIN line to the end of the line the END line
	// stands on: the text after the END line is dropped up to the line feed.
	dropLine bool
	midLine  bool // in[0] does not start a line (a Writer dropped the text before it)
}

func (e *stream) window() int { return ScanWindow + e.s.set.longest }

func (e *stream) segment() int { return max(minSegment, 4*e.window()) }

// process writes the scrubbed form of in[pos:] to dst as far as it can decide it, and returns
// dst and the position up to which in is written. in[:pos] is context already written.
func (e *stream) process(dst, in []byte, pos int, final bool) ([]byte, int) {
	for pos < len(in) {
		switch {
		case e.discard != nil:
			n, done := e.skipDiscard(in[pos:], final)
			pos += n
			if !done {
				return dst, pos
			}
		case e.dropLine:
			n, done := e.skipLine(in[pos:], final)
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
	from := max(0, pos-e.window())
	if nl := bytes.LastIndexByte(in[from:pos], '\n'); nl >= 0 {
		from += nl + 1
	}
	r := in[from:end]
	off := pos - from
	bol := !e.midLine
	if from > 0 {
		bol = in[from-1] == '\n'
	}
	e.find(r, bol)
	stop := len(r)
	if cut {
		stop = e.cutAt(len(r), off)
	}
	if off == 0 && e.holdBack(r, bol) {
		return dst, from + stop
	}
	dst = e.emit(dst, r, off, stop)
	return dst, from + stop
}

// holdBack keeps a region that ends in an open block out of the output for now: the text before
// the block and the block's marker wait in e.hold for the text after the END line, which stands
// on the same line of the output. scanHeld then reads the whole output line as one region, so it
// is a fixed point like any other line. A region with context before it (a cut long line) is
// not held, and none whose held text would pass the segment size: emit then writes the marker
// and the rest of the output line is dropped (dropLine).
func (e *stream) holdBack(r []byte, bol bool) bool {
	n := len(e.spans)
	if n == 0 || !e.spans[n-1].open {
		return false
	}
	s := &e.spans[n-1]
	if s.start+len(s.kind.Marker()) > e.segment() {
		return false
	}
	e.discard = append(e.discard[:0], r[s.labelStart:s.labelEnd]...)
	e.hold = append(append(e.hold[:0], r[:s.start]...), s.kind.Marker()...) // r may be e.hold itself
	e.holdBOL = bol
	return true
}

// scanHeld scrubs the held text with in[pos:end], the text after the block on the END line, as
// one region, and writes all of it. If the two are longer than a segment (cut: the line does
// not even end within one), the held text is written alone and the text after the END line is
// dropped to the line feed: the block's marker stands for it. At most one segment is held.
func (e *stream) scanHeld(dst, in []byte, pos, end int, cut bool) ([]byte, int) {
	if cut || len(e.hold)+end-pos > e.segment() {
		e.dropLine = true
		return e.flushHeld(dst), pos
	}
	r := append(e.hold, in[pos:end]...)
	e.hold = r[:0]
	e.find(r, e.holdBOL)
	if !e.holdBack(r, e.holdBOL) {
		dst = e.emit(dst, r, 0, len(r))
	}
	return dst, end
}

// flushHeld writes the held text as a region of its own: nothing follows the block (the stream
// or the record ends), or what follows is dropped.
func (e *stream) flushHeld(dst []byte) []byte {
	r := e.hold
	e.hold = r[:0]
	e.find(r, e.holdBOL)
	return e.emit(dst, r, 0, len(r))
}

// cutAt is the cut of a long line: the window before the region's end, moved past any match
// that crosses it; a match that reaches the region's end starts tail mode.
func (e *stream) cutAt(n, off int) int {
	c := max(off+1, n-e.window())
	for _, s := range e.spans {
		if s.start < c && s.end > c {
			c = s.end
		}
	}
	if c == n && len(e.spans) > 0 {
		last := e.spans[len(e.spans)-1]
		e.tail = last.end == n && !last.open // an open block goes on in discard mode
	}
	return c
}

// emit writes r[off:stop] with the spans replaced.
func (e *stream) emit(dst, r []byte, off, stop int) []byte {
	at := off
	for i := range e.spans {
		s := &e.spans[i]
		if s.end <= off || s.start >= stop {
			continue
		}
		start := max(s.start, off)
		dst = append(dst, r[at:start]...)
		dst = e.write(dst, s)
		if s.rep == repDiscard && s.open {
			e.discard = append(e.discard[:0], r[s.labelStart:s.labelEnd]...)
			e.dropLine = true
		}
		at = min(s.end, stop)
	}
	return append(dst, r[at:stop]...)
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

// skipDiscard drops input up to and including the END line of the open block.
func (e *stream) skipDiscard(rest []byte, final bool) (int, bool) {
	end := pemEnd(rest, e.discard)
	if end >= 0 {
		e.discard = nil
		return end, true
	}
	if final {
		e.discard = nil
		return len(rest), true
	}
	keep := len(pemEndPrefix) + len(e.discard) + len(pemDashes)
	return max(0, len(rest)-keep), false
}

// skipLine drops the rest of a line in dropLine mode. A block that begins in the dropped text
// and does not end on the line is still a block: discard mode takes over at its BEGIN line, and
// dropping goes on after its END line. Without the line's end in rest, the bytes that can still
// become a BEGIN line stay unread.
func (e *stream) skipLine(rest []byte, final bool) (int, bool) {
	line, whole := rest, final
	if nl := bytes.IndexByte(rest, '\n'); nl >= 0 {
		line, whole = rest[:nl], true
	}
	for from := 0; ; {
		i := bytes.Index(line[from:], []byte(pemBeginPrefix))
		if i < 0 {
			break
		}
		i += from
		from = i + len(pemBeginPrefix)
		label, ok := blockLabel(line[from:])
		if !ok && !whole && len(line)-from < maxPEMLabel+len(pemDashes) {
			return i, false
		}
		if !ok {
			continue
		}
		from += len(label) + len(pemDashes)
		end := pemEnd(line[from:], label)
		if end < 0 {
			e.discard = append(e.discard[:0], label...)
			return from, true
		}
		from += end
	}
	if whole {
		e.dropLine = false
		return len(line), true
	}
	return max(0, len(line)-len(pemBeginPrefix)+1), false
}

// skipToken drops bytes up to the next white space or separator.
func skipToken(rest []byte) (int, bool) {
	for i, c := range rest {
		if isSpace(c) || isSeparator(c) {
			return i, true
		}
	}
	return len(rest), false
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' }

// isSeparator: the separators of the token lexer (5.3 point 1).
func isSeparator(c byte) bool {
	switch c {
	case '"', '\'', '(', ')', '<', '>', '[', ']', '{', '}', ',', ';':
		return true
	}
	return false
}

// find collects the merged spans of region r; lineStart says whether r starts a line. A region
// without a match is read once; one with matches is settled (rescan.go).
func (e *stream) find(r []byte, lineStart bool) {
	e.spans = e.detect(e.spans[:0], r, e.viewOf(r), lineStart)
	e.spans = dropProtected(e.spans, r)
	e.spans = merge(e.spans)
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
