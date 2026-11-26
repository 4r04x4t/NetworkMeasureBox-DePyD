package redact

import "sort"

// maxRounds bounds the passes of settle over one region. Each pass that finds something masks at
// least one more clear byte or joins two spans, so the loop ends by itself; the bound limits the
// cost of a region built to need many passes (a chain of matches of which each is uncovered only
// by the one before, 4.11).
const maxRounds = 8

// settle makes the output of the region a fixed point: the region is written out as it would
// be emitted, and every rule runs again over that text, exactly as a later Scrub of the output
// does (find runs the same rules over the same text). What is found there is masked too, and
// the output is read again until a pass finds nothing. Spans are only added or joined, so
// nothing masked by an earlier pass comes back. If the bound is reached the whole region is
// masked (giveUp): no text is emitted that a further pass would still mask (idempotence, T-33).
func (e *stream) settle(r []byte, lineStart bool) {
	first := e.macs.len()
	for round := 0; round < maxRounds; round++ {
		e.macs.truncate(first)
		out := e.render(r)
		n := len(e.spans)
		e.spans = e.detect(e.spans, out, e.viewOf(out), lineStart)
		found := dropProtected(e.spans[n:], out)
		toRegion(e.spans[:n], found)
		found = e.clipped(found)
		if e.clip > 0 {
			found = uncovered(e.spans[:n], found) // a cut span may be one the region has
		}
		if len(found) == 0 {
			e.spans = e.spans[:n]
			e.macs.truncate(first)
			return
		}
		e.spans = merge(e.spans[:n+len(found)])
	}
	e.macs.truncate(first)
	e.spans = giveUp(e.spans, r)
}

// render writes the whole region with its spans replaced and notes where each span's text
// stands in the result. MAC numbers are given as emit gives them (settle takes them back).
func (e *stream) render(r []byte) []byte {
	out, at := e.out[:0], 0
	for i := range e.spans {
		s := &e.spans[i]
		out = append(out, r[at:s.start]...)
		s.outStart = len(out)
		out = e.write(out, s)
		s.outEnd = len(out)
		at = s.end
	}
	e.out = append(out, r[at:]...)
	return e.out
}

// toRegion turns the offsets of spans found in the rendered text into offsets of the region.
// An offset inside the written form of a span moves out to that span's bound, so a match that
// touches a marker or pseudonym takes in the whole value behind it. A pseudonym that touches an
// older span becomes a plain marker (it cannot be written as the pseudonym of both).
func toRegion(have, found []span) {
	for i := range found {
		f := &found[i]
		var in1, in2 bool
		f.start, in1 = regionStart(have, f.start)
		f.end, in2 = regionEnd(have, f.end)
		if f.rep == repDiscard {
			f.labelStart, _ = regionStart(have, f.labelStart)
			f.labelEnd, _ = regionEnd(have, f.labelEnd)
		}
		if f.pseudonym() && (in1 || in2) {
			*f = span{start: f.start, end: f.end, kind: KindSecret}
		}
	}
}

// uncovered keeps the spans of found that no span of have (sorted, disjoint) holds whole.
func uncovered(have, found []span) []span {
	out := found[:0]
	for _, f := range found {
		i := sort.Search(len(have), func(k int) bool { return have[k].end >= f.end })
		if i == len(have) || have[i].start > f.start {
			out = append(out, f)
		}
	}
	return out
}

// regionStart maps the start offset a of the rendered text; the flag says it lay in a span.
func regionStart(have []span, a int) (int, bool) {
	i := sort.Search(len(have), func(k int) bool { return have[k].outStart > a }) - 1
	if i < 0 {
		return a, false
	}
	if h := &have[i]; a < h.outEnd {
		return h.start, true
	}
	return have[i].end + a - have[i].outEnd, false
}

// regionEnd maps the end offset b of the rendered text; the flag says it lay in a span.
func regionEnd(have []span, b int) (int, bool) {
	i := sort.Search(len(have), func(k int) bool { return have[k].outStart >= b }) - 1
	if i < 0 {
		return b, false
	}
	if h := &have[i]; b <= h.outEnd {
		return h.end, true
	}
	return have[i].end + b - have[i].outEnd, false
}

// giveUp replaces the spans with one secret span over the whole region (its line feed stays).
// A block left open stays open, so discard mode goes on.
func giveUp(spans []span, r []byte) []span {
	end := len(r)
	if end > 0 && r[end-1] == '\n' {
		end--
	}
	last := spans[len(spans)-1]
	all := span{end: end, kind: KindSecret, until: last.until}
	if last.rep == repDiscard && last.open {
		all = last
		all.start = 0
	}
	if all.end == 0 {
		return spans[:0]
	}
	return append(spans[:0], all)
}
