package redact

import (
	"unicode"
	"unicode/utf8"
)

// foldRune maps a rune to the smallest rune of its simple case-folding orbit, the equivalence of
// strings.EqualFold (4.4 point 1, Case). Full folding that changes the number of letters (ß
// against SS) is not covered (documented limit).
func foldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if r >= 'a' && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	low := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		low = min(low, f)
	}
	return low
}

// foldString is the folded form of a needle.
func foldString(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		out = utf8.AppendRune(out, foldRune(r))
	}
	return out
}
