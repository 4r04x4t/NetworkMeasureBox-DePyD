package log

import (
	"strconv"
	"time"
)

// timeLayout is the line's time: RFC 3339 UTC with exactly three fraction digits and Z.
const timeLayout = "2006-01-02T15:04:05.000Z"

// seqWidth is the room reserved for seq while a line is measured: seq stays below 2^53, at most
// 16 digits. The seq is put in under the ring's lock (splice), so the line is encoded outside it.
const seqWidth = 16

// unknownBoot is the boot of a line written while Clock.Boot() is unknown (B24, accepted
// 2026-11-12): F-04c 3.6.1 makes boot and mono "always", so the line carries 00000000 and 0, with
// clock = unsynced; a reader never orders such lines by mono.
const unknownBoot = "00000000"

// textField is a free-text field: its encoded original and the limit in force. The cut is always
// made from the original, so a second, line-level cut gives one marker with the whole removal.
type textField struct {
	orig  []byte
	limit int
}

// out is the field as written and the encoded bytes removed from it; a limit too small for the
// marker leaves the text out (n = the whole original).
func (t textField) out() ([]byte, int) {
	enc, n := cutText(t.orig, t.limit)
	if enc == nil && len(t.orig) > 0 {
		return nil, len(t.orig)
	}
	return enc, n
}

// parts are the prepared fields of one line, every text already scrubbed and JSON-escaped.
type parts struct {
	st           *compState
	level        Level
	comp, sub    string
	event        string
	msg          textField
	own, members []member
	err          textField
	hasErr       bool
	stack        textField
	src          string
	ev           int64
	hasEv        bool
	internal     bool // a sink_failed line: its own failure is counted, never reported again
	scrub        *textScrub
	vp           *valuesPrep
	given        string // a refused event code, scrubbed
	hasGiven     bool
	dropped      int // encoded bytes of the values members dropped by the value or line rule

	// stamp
	time     time.Time
	boot     string
	mono     int64
	pid      int
	unsynced bool
}

// encoded is a line without its seq: head ends with `"seq":`, tail starts after the number.
// spans are the places of the event, msg, values and err values inside head.
type encoded struct {
	head, tail []byte
	spans      [spanCount]span
}

// mark records the span of what was appended to b since start.
func (e *encoded) mark(i int, start int, b []byte) { e.spans[i] = span{int32(start), int32(len(b))} } // #nosec G115 -- a line is at most 16 KiB

// size is the line's length with the widest seq.
func (e encoded) size() int { return len(e.head) + seqWidth + len(e.tail) }

// withSeq is the whole line.
func (e encoded) withSeq(seq int64) []byte {
	b := make([]byte, 0, len(e.head)+20+len(e.tail))
	b = append(b, e.head...)
	b = strconv.AppendInt(b, seq, 10)
	return append(b, e.tail...)
}

// values returns the values object's members: the logger's own first, then the caller's.
func (p *parts) values() []member {
	if len(p.own) == 0 {
		return p.members
	}
	out := make([]member, 0, len(p.own)+len(p.members))
	return append(append(out, p.own...), p.members...)
}

// encode builds the line in the key order of F-04c 3.6.1.
func (p *parts) encode() encoded {
	msg, nMsg := p.msg.out()
	errText, nErr := p.err.out()
	stack, nStack := p.stack.out()
	cut := nMsg + nErr + nStack + keptCut(p.members) + p.dropped
	b := make([]byte, 0, 256+len(msg)+len(errText)+len(stack))
	b = append(b, `{"time":"`...)
	b = p.time.UTC().AppendFormat(b, timeLayout)
	b = append(b, `","level":"`...)
	b = append(b, p.level.String()...)
	b = append(b, `","comp":"`...)
	b = append(b, p.comp...)
	if p.sub != "" {
		b = append(b, `","sub":"`...)
		b = append(b, p.sub...)
	}
	var e encoded
	b = append(b, `","event":"`...)
	at := len(b)
	b = append(b, p.event...)
	e.mark(spanEvent, at, b)
	b = append(b, `","msg":`...)
	at = len(b)
	b = appendQuoted(b, msg)
	e.mark(spanMsg, at, b)
	if vs := p.values(); len(vs) > 0 {
		b = append(b, `,"values":`...)
		at = len(b)
		b = appendObject(b, vs)
		e.mark(spanValues, at, b)
	}
	if p.hasErr && (len(errText) > 0 || len(p.err.orig) == 0) {
		b = append(b, `,"err":`...)
		at = len(b)
		b = appendQuoted(b, errText)
		e.mark(spanErr, at, b)
	}
	if len(stack) > 0 {
		b = appendQuoted(append(b, `,"stack":`...), stack)
	}
	b = append(b, `,"boot":"`...)
	b = append(b, p.boot...)
	b = strconv.AppendInt(append(b, `","mono":`...), p.mono, 10)
	b = strconv.AppendInt(append(b, `,"pid":`...), int64(p.pid), 10)
	b = append(b, `,"seq":`...)
	e.head, e.tail = b, p.encodeTail(cut)
	return e
}

func (p *parts) encodeTail(cut int) []byte {
	var t []byte
	if p.src != "" {
		t = appendQuoted(append(t, `,"src":`...), escapedString(p.src))
	}
	if p.unsynced {
		t = append(t, `,"clock":"unsynced"`...)
	}
	if p.hasEv {
		t = appendInt(append(t, `,"ev":`...), p.ev)
	}
	if cut > 0 {
		t = strconv.AppendInt(append(t, `,"cut":`...), int64(cut), 10)
	}
	return append(t, '}', '\n')
}

// fit applies the field limits and then the line limit (brief 3.1.9): a line still too long is
// cut in values (members from the last back), then stack, then msg (F-04c 3.6.1 order), and cut
// is the total of encoded bytes removed by both rules.
func (p *parts) fit() encoded {
	p.msg.limit, p.err.limit, p.stack.limit = MsgMax, ErrMax, StackMax
	var n int
	p.members, n = fitMembers(p.own, p.members, ValuesMax)
	p.dropped += n
	e := p.encode()
	if e.size() <= LineMax {
		return e
	}
	return p.fitLine(e)
}

// fitLine shrinks values, stack and msg in that order until the line fits. The reserve covers
// the cut member, which the encoding adds once anything is removed.
func (p *parts) fitLine(e encoded) encoded {
	const cutReserve = len(`,"cut":`) + 6
	over := func(e encoded) int { return e.size() + cutReserve - LineMax }
	if o := over(e); o > 0 && len(p.members) > 0 {
		var n int
		p.members, n = fitMembers(p.own, p.members, max(valuesLen(p.own, p.members)-o, 2))
		p.dropped += n
		e = p.encode()
	}
	for _, t := range []*textField{&p.stack, &p.msg} {
		if o := over(e); o > 0 && len(t.orig) > 0 {
			cur, _ := t.out()
			t.limit = max(len(cur)-o, 0)
			e = p.encode()
		}
	}
	return e
}
