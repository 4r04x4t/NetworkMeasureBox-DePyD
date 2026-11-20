package redact

import (
	"bytes"
	"slices"
	"strconv"
)

// rep is how a span is written.
type rep uint8

const (
	repMarker  rep = iota // the kind's marker
	repMAC                // the MAC pseudonym of 4.5
	repEUI                // an IPv6 address whose identifier is a modified EUI-64 (4.5)
	repDiscard            // a block shape in discard mode (4.4 point 6)
)

// span is one match: bytes [start, end) of the region are replaced.
type span struct {
	start, end int
	kind       Kind
	rep        rep
	mac        uint64  // repMAC, repEUI: the 48-bit address
	prefix     [8]byte // repEUI: the first 64 bits of the address
	open       bool    // repDiscard: no END line in the region
	needle     int     // index+1 of the needle that matched; 0 for a structural rule
	// repDiscard: where the block's label stands in the region (offsets, not a slice: the text
	// a later round reads is a buffer that the next round writes over).
	labelStart, labelEnd int
	// Where render wrote the span in the rendered text.
	outStart, outEnd int
}

func (s *span) length() int { return s.end - s.start }

func (s *span) pseudonym() bool { return s.rep == repMAC || s.rep == repEUI }

// beats reports whether s wins over o in a merged group: a block in discard mode always wins,
// then a marker over a MAC pseudonym (the pseudonym's text could be read again as part of a pair,
// so the union would not be idempotent), then the longer span, then the higher kind (4.4 point 1,
// Overlap).
func (s *span) beats(o *span) bool {
	if (s.rep == repDiscard) != (o.rep == repDiscard) {
		return s.rep == repDiscard
	}
	if s.pseudonym() != o.pseudonym() {
		return !s.pseudonym()
	}
	if s.length() != o.length() {
		return s.length() > o.length()
	}
	return s.kind < o.kind
}

func cmpSpan(a, b span) int {
	if a.start != b.start {
		return a.start - b.start
	}
	return b.end - a.end
}

// merge sorts the spans and merges overlapping ones into their union, written as the winner
// (5.3 point 2). The union never leaves a byte of either span in the output.
func merge(spans []span) []span {
	slices.SortFunc(spans, cmpSpan)
	out := spans[:0]
	for _, s := range spans {
		n := len(out)
		if n == 0 || s.start >= out[n-1].end {
			out = append(out, s)
			continue
		}
		last := &out[n-1]
		end := max(last.end, s.end)
		if s.beats(last) {
			start := last.start
			*last = s
			last.start = start
		}
		last.end = end
	}
	return out
}

// dropProtected removes spans that lie wholly inside a marker already in the text, so a second
// pass leaves markers as they are (idempotence, T-33). The structural rules do not read marker
// text at all (opaque.go); this is for the needles, which match the text itself, and for a value
// that is exactly one marker.
func dropProtected(spans []span, r []byte) []span {
	out := spans[:0]
	for _, s := range spans {
		if !insideMarker(r, s.start, s.end) {
			out = append(out, s)
		}
	}
	return out
}

// maxMarker bounds the search for the brackets of a marker around a span.
const maxMarker = 40

func insideMarker(r []byte, start, end int) bool {
	from := max(0, start-maxMarker)
	lo := bytes.LastIndexByte(r[from:min(start+1, len(r))], '[')
	if lo < 0 {
		return false
	}
	lo += from
	hi := bytes.IndexByte(r[lo:min(len(r), lo+maxMarker)], ']')
	if hi < 0 {
		return false
	}
	hi += lo
	return hi >= end-1 && isMarkerText(r[lo:hi+1])
}

// isMarkerText reports whether t is exactly a marker of 4.2 or a bracketed MAC form of 4.5;
// a bracket that only starts like one is outside text and gets no protection (review round 2).
func isMarkerText(t []byte) bool {
	in := t[1 : len(t)-1]
	for k := KindSecret; k < kindEnd; k++ {
		if k != KindMAC && string(t) == k.Marker() {
			return true
		}
	}
	if string(in) == "MAC-OVERFLOW" {
		return true
	}
	if len(in) > 9 && isVendor(in[:8]) && in[8] == ':' {
		in = in[9:]
	}
	if rest, ok := bytes.CutPrefix(in, []byte("MAC-LOCAL-")); ok {
		return isPseudonymNumber(rest)
	}
	rest, ok := bytes.CutPrefix(in, []byte("MAC-"))
	return ok && isPseudonymNumber(rest)
}

// isVendor reports whether v is the lower-case xx:xx:xx prefix appendVendor writes.
func isVendor(v []byte) bool {
	for i, c := range v {
		if i%3 == 2 {
			if c != ':' {
				return false
			}
		} else if !isDigit(c) && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// isPseudonymNumber reports whether d is a MAC number as appendMAC writes it (two digits or more).
func isPseudonymNumber(d []byte) bool {
	if len(d) < 2 {
		return false
	}
	for _, c := range d {
		if !isDigit(c) {
			return false
		}
	}
	return true
}

// macTable numbers MAC addresses in order of first appearance, per Writer or Scrub call (5.5).
type macTable struct {
	addrs []uint64
	index map[uint64]int
}

// MaxMACs is the pseudonym limit of 4.11; beyond it [MAC-OVERFLOW] is written.
const MaxMACs = 65536

const macLinear = 64 // below this many addresses a linear search is used

func (t *macTable) number(a uint64) (int, bool) {
	if t.index == nil {
		for i, x := range t.addrs {
			if x == a {
				return i + 1, true
			}
		}
	} else if i, ok := t.index[a]; ok {
		return i + 1, true
	}
	if len(t.addrs) >= MaxMACs {
		return 0, false
	}
	t.addrs = append(t.addrs, a)
	if t.index == nil && len(t.addrs) > macLinear {
		t.index = make(map[uint64]int, 2*macLinear)
		for i, x := range t.addrs {
			t.index[x] = i
		}
	} else if t.index != nil {
		t.index[a] = len(t.addrs) - 1
	}
	return len(t.addrs), true
}

func (t *macTable) len() int { return len(t.addrs) }

// truncate forgets the addresses numbered after the first n.
func (t *macTable) truncate(n int) {
	if t.index != nil {
		for _, a := range t.addrs[n:] {
			delete(t.index, a)
		}
	}
	t.addrs = t.addrs[:n]
}

func (t *macTable) reset() {
	t.addrs = t.addrs[:0]
	t.index = nil
}

// appendMAC writes the pseudonym of a MAC (4.5): universal "<prefix>:[MAC-n]", local
// "[MAC-LOCAL-n]"; eui puts the whole identifier in one bracketed group.
func appendMAC(dst []byte, t *macTable, a uint64, eui bool) []byte {
	n, ok := t.number(a)
	if !ok {
		return append(dst, "[MAC-OVERFLOW]"...)
	}
	local := (a>>40)&0x02 != 0
	switch {
	case local:
		dst = append(dst, "[MAC-LOCAL-"...)
	case eui:
		dst = append(dst, '[')
		dst = appendVendor(dst, a)
		dst = append(dst, ":MAC-"...)
	default:
		dst = appendVendor(dst, a)
		dst = append(dst, ":[MAC-"...)
	}
	if n < 10 {
		dst = append(dst, '0')
	}
	dst = strconv.AppendInt(dst, int64(n), 10)
	return append(dst, ']')
}

func appendVendor(dst []byte, a uint64) []byte {
	for i := 0; i < 3; i++ {
		if i > 0 {
			dst = append(dst, ':')
		}
		o := byte(a >> (40 - 8*i)) // #nosec G115 -- one octet of the 48-bit address on purpose
		dst = append(dst, lowerHex[o>>4], lowerHex[o&0xf])
	}
	return dst
}
