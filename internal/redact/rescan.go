package redact

import "slices"

// maxRescan bounds the rounds of rescan over one region (each round is one more pass of every
// detector; a round is needed only for a match that the round before uncovered).
const maxRescan = 4

// Bytes of the stand-in text of rescan: a marker starts with '[' and ends with ']'.
const (
	fillOpen  = '['
	fillClose = ']'
	fillBody  = 'X'
)

// rescan runs the detectors again over the region as a second Scrub would read it: every span
// found so far stands in the text as its marker does, '[' ... ']'. A detector that looks at the
// byte beside its match (a MAC, an address or a token shape "not inside a longer word") decides
// differently there when that byte belongs to a span, which is replaced: without this the match
// was left in the first output and masked in the second (not idempotent, FZ-01: a MAC right
// before a needle). Spans are only added, so nothing masked by the first pass is kept by this
// one. A region whose spans all stand between inert bytes is not read again.
func (e *stream) rescan(r []byte, lineStart bool) {
	for round := 0; round < maxRescan && edgesMatter(r, e.spans); round++ {
		e.virt = fillSpans(append(e.virt[:0], r...), e.spans)
		n := len(e.spans)
		e.spans = e.detect(e.spans, e.virt, lineStart)
		e.spans = append(e.spans[:n], uncovered(e.spans[:n], e.spans[n:], e.virt)...)
		if len(e.spans) == n {
			return
		}
		e.spans = merge(e.spans)
	}
}

// fillSpans writes the stand-in of each span over its bytes in v. The pseudonym of a universal
// MAC and of an EUI-64 address starts with text of the address, so their first byte stays.
func fillSpans(v []byte, spans []span) []byte {
	for i := range spans {
		s := &spans[i]
		b := v[s.start:s.end]
		for j := range b {
			b[j] = fillBody
		}
		if len(b) == 0 {
			continue
		}
		if !s.startsWithText() {
			b[0] = fillOpen
		}
		b[len(b)-1] = fillClose
	}
	return v
}

// startsWithText: the written form starts with bytes of the address, not with a bracket (4.5).
func (s *span) startsWithText() bool {
	local := (s.mac>>40)&0x02 != 0
	return s.rep == repEUI || (s.rep == repMAC && !local)
}

// uncovered returns the spans of found that reach outside every span of have (sorted, apart) and
// do not lie inside a marker of the text. The result is written over found.
func uncovered(have, found []span, v []byte) []span {
	out := found[:0]
	for _, f := range found {
		i, _ := slices.BinarySearchFunc(have, f.start, func(h span, start int) int {
			if h.end <= start {
				return -1
			}
			return 1
		})
		covered := i < len(have) && have[i].start <= f.start && f.end <= have[i].end
		if !covered && f.end > f.start && !insideMarker(v, f.start, f.end) {
			out = append(out, f)
		}
	}
	return out
}

// edgesMatter reports whether some span touches a byte that can belong to another match: only
// then can the span's replacement change what a detector finds beside it.
func edgesMatter(r []byte, spans []span) bool {
	for i := range spans {
		s := &spans[i]
		if (s.start > 0 && !inertBefore(r, s.start)) || (s.end < len(r) && !inertAfter(r, s.end)) {
			return true
		}
	}
	return false
}

// inertBefore: no match of any rule ends with the byte before at and looks at the byte at at.
// White space and the lexer's separators end every token; '=' ends only a WireGuard key and ':'
// only an address in "::".
func inertBefore(r []byte, at int) bool {
	switch c := r[at-1]; {
	case isSpace(c) || isSeparator(c):
		return true
	case c == '=':
		return at-1 < wgKeyChars || run(r, at-1-wgKeyChars, isB64) < at-1
	case c == ':':
		return at < 2 || r[at-2] != ':'
	}
	return false
}

// inertAfter: no match of any rule starts with the byte at at and looks at the byte before it.
// '=' and a single ':' start no match (an address may start with "::").
func inertAfter(r []byte, at int) bool {
	switch c := r[at]; {
	case isSpace(c) || isSeparator(c) || c == '=':
		return true
	case c == ':':
		return at+1 >= len(r) || r[at+1] != ':'
	}
	return false
}
