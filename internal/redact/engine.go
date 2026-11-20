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
// context and no cut inside a match.
type stream struct {
	s       *Scrubber
	profile Profile
	spans   []span
	virt    []byte // rescan's copy of the region
	macs    *macTable
	discard []byte // the label of the open block in discard mode
	tail    bool   // a match ran up to a cut: drop to the end of its token (fails closed)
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
			dst, pos = e.scan(dst, in, pos, end, cut)
		}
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
	e.find(r, from == 0 || in[from-1] == '\n')
	stop := len(r)
	if cut {
		stop = e.cutAt(len(r), off)
	}
	dst = e.emit(dst, r, off, stop)
	return dst, from + stop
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
		e.tail = last.end == n && last.rep != repDiscard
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
	case repDiscard:
		if s.open {
			e.discard = append(e.discard[:0], s.label...)
		}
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

// find collects the merged spans of region r; lineStart says whether r starts a line.
func (e *stream) find(r []byte, lineStart bool) {
	e.spans = e.detect(e.spans[:0], r, lineStart)
	e.spans = dropProtected(e.spans, r)
	e.spans = merge(e.spans)
	e.rescan(r, lineStart)
}

// detect appends the matches of every rule in text r.
func (e *stream) detect(spans []span, r []byte, lineStart bool) []span {
	set, p := e.s.set, e.profile
	spans = findExact(spans, r, set.exact, p)
	spans = findFolded(spans, r, set.fold, p)
	spans = findStructural(spans, r, lineStart)
	if p.treats(KindMAC) == pseudonym {
		spans = findMACs(spans, r)
	}
	if len(set.addrs) > 0 || p.treats(KindMAC) == pseudonym {
		spans = findAddrs(spans, r, set.addrs, p)
	}
	return spans
}

// findStructural runs rules 2-7 of 4.4 (they apply in every profile).
func findStructural(spans []span, r []byte, lineStart bool) []span {
	spans = findBlocks(spans, r)
	spans = findUserinfo(spans, r)
	spans = findQuery(spans, r)
	spans = findBotPath(spans, r)
	spans = findPairs(spans, r, lineStart)
	spans = findShapes(spans, r)
	spans = findWireGuard(spans, r)
	return findEmails(spans, r)
}
