package redact

import (
	"bytes"
	"sort"
)

// What the stream drops unread: the body of a block in discard mode, the rest of a line, the
// rest of a token; and where a block ends, the block that is open after it.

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

// blockBefore looks, where a block has just ended at pos, for the BEGIN line of another block
// before the END line on its line (in the context a region at pos is read with) that has no END
// line of its own before pos. That block is the open one now: discard mode goes on with its
// label, in every mode of the line (held, dropped). A stream that reads the END line's rest
// with that context finds the same block (f8d9099 did); here the rest of the line may be
// joined to a held line or dropped unread, so it is looked for where the block ends.
//
// The search is a walk from the context's start: to the next BEGIN line, past its END line,
// and on. On a line of many blocks each block ends here, and walking the whole window again
// each time cost a window per block, so the walk is kept (e.bb) for the next block of the same
// process call: it goes on from where it stopped, and a walk from a later context start goes
// on from the old one as soon as it reaches a place the old walk stood at (from there on the
// two walks are the same).
func (e *stream) blockBefore(in []byte, pos int) {
	from := max(e.lineStart(in, pos), pos-e.window())
	old, walk := e.bb, e.bbNext[:0]
	if !e.bbOK {
		old = nil
	}
	old = old[min(len(old), sort.SearchInts(old, from)):]
	at := from
	walk = append(walk, at)
	merged := func() {
		if k := sort.SearchInts(old, at); k < len(old) && old[k] == at {
			walk, at, old = append(walk, old[k+1:]...), old[len(old)-1], nil
		}
	}
	merged()
	defer func() { e.bb, e.bbNext = walk, e.bb[:0] }()
	e.bbOK = true
	for {
		i := bytes.Index(in[at:pos], []byte(pemBeginPrefix))
		if i < 0 {
			walk = append(walk, max(at, pos-len(pemBeginPrefix)+1)) // no BEGIN line starts before
			return
		}
		begin := at + i
		at = begin + len(pemBeginPrefix)
		label, ok := blockLabel(in[at:pos])
		if !ok && pos-at < maxPEMLabel+len(pemDashes) {
			walk = append(walk, begin) // the label may go on after pos: read it again next time
			return
		}
		if !ok {
			walk = append(walk, at)
			merged()
			continue
		}
		at += len(label) + len(pemDashes)
		end := pemEnd(in[at:pos], label)
		if end < 0 {
			e.discard = append(e.discard[:0], label...)
			e.bbOK = false
			return
		}
		at += end
		walk = append(walk, at)
		merged()
	}
}

// lineStart returns where the line of in[pos] starts, the line feeds before pos being looked
// for once in a process call (e.ls is the line start of e.lsPos).
func (e *stream) lineStart(in []byte, pos int) int {
	if e.lsPos < 0 || e.lsPos > pos {
		e.lsPos, e.ls = 0, 0
	}
	if nl := bytes.LastIndexByte(in[e.lsPos:pos], '\n'); nl >= 0 {
		e.ls = e.lsPos + nl + 1
	}
	e.lsPos = pos
	return e.ls
}

// skipLine drops the rest of a line in dropLine mode. A block that begins in the dropped text
// is still a block: discard mode takes over at its BEGIN line, wherever its END line stands, and
// dropping goes on after that (so the place where it ends is looked at as after any block,
// blockBefore). Without the line's end in in, the bytes that can still become a BEGIN line
// stay unread.
func (e *stream) skipLine(in []byte, pos int, final bool) (int, bool) {
	if e.nl < pos {
		e.nl = len(in)
		if nl := bytes.IndexByte(in[pos:], '\n'); nl >= 0 {
			e.nl = pos + nl
		}
	}
	line, whole := in[pos:e.nl], final || e.nl < len(in)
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
		if ok {
			e.discard = append(e.discard[:0], label...)
			return from + len(label) + len(pemDashes), true
		}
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
