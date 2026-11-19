package redact

import (
	"unicode"
	"unicode/utf8"
)

// findExact matches the needles of the exact kinds over the raw bytes (4.4 point 1).
func findExact(spans []span, r []byte, a *automaton, p Profile) []span {
	if len(a.pats) == 0 {
		return spans
	}
	var s int32
	for i, c := range r {
		s = a.step(s, c)
		if a.own[s] < 0 && a.dict[s] == 0 {
			continue
		}
		end := i + 1
		a.matches(s, func(pt *pattern) {
			if p.Masks(pt.kind) {
				spans = append(spans, span{start: end - pt.length, end: end, kind: pt.kind, needle: pt.key + 1})
			}
		})
	}
	return spans
}

// findFolded matches the needles of the folding kinds over the simple-folded runes of the text;
// spans keep the original byte offsets (5.3 point 5).
func findFolded(spans []span, r []byte, a *automaton, p Profile) []span {
	if len(a.pats) == 0 {
		return spans
	}
	var s int32
	var buf [utf8.UTFMax]byte
	for i := 0; i < len(r); {
		if c := r[i]; c < utf8.RuneSelf {
			if c >= 'a' && c <= 'z' {
				c -= 'a' - 'A'
			}
			s = a.step(s, c)
			i++
		} else {
			c, size := utf8.DecodeRune(r[i:])
			n := utf8.EncodeRune(buf[:], foldRune(c))
			for _, b := range buf[:n] {
				s = a.step(s, b)
			}
			i += size
		}
		if a.own[s] >= 0 || a.dict[s] != 0 {
			spans = foldedMatches(spans, r, a, s, i, p)
		}
	}
	return spans
}

func foldedMatches(spans []span, r []byte, a *automaton, s int32, end int, p Profile) []span {
	a.matches(s, func(pt *pattern) {
		start := runesBack(r, end, pt.runes)
		if !p.Masks(pt.kind) || (pt.boundary && !atBoundary(r, start, end)) {
			return
		}
		spans = append(spans, span{start: start, end: end, kind: pt.kind, needle: pt.key + 1})
	})
	return spans
}

// runesBack returns the offset n runes before end.
func runesBack(r []byte, end, n int) int {
	for ; n > 0 && end > 0; n-- {
		_, size := utf8.DecodeLastRune(r[:end])
		end -= size
	}
	return end
}

// atBoundary: the match is not preceded or followed by a letter, digit, '_' or '-' (4.4 point 1;
// Unicode letters count as letters).
func atBoundary(r []byte, start, end int) bool {
	if start > 0 {
		c, _ := utf8.DecodeLastRune(r[:start])
		if isWordRune(c) {
			return false
		}
	}
	if end < len(r) {
		c, _ := utf8.DecodeRune(r[end:])
		if isWordRune(c) {
			return false
		}
	}
	return true
}

func isWordRune(c rune) bool {
	return c == '_' || c == '-' || unicode.IsLetter(c) || unicode.IsDigit(c)
}
