package log

import (
	"strconv"
	"unicode/utf8"
)

// The string form of brief 3.1.1, identical on every architecture and in the C code base:
// escaped only where JSON requires it (", \, control characters as \n, \r, \t or lower-case
// \u00xx), every other character literal (no HTML escaping, U+2028 and U+2029 literal), and each
// byte that starts no valid UTF-8 sequence replaced by one U+FFFD (a run of n such bytes gives n,
// as encoding/json and a Go range over a string do; vector log.line.invalid-utf8-bytes).

const hexDigits = "0123456789abcdef"

// appendEscaped appends the JSON string content of s (without quotes).
func appendEscaped(dst []byte, s string) []byte {
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			dst = appendASCII(dst, c)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			dst = append(dst, "�"...)
		} else {
			dst = append(dst, s[i:i+size]...)
		}
		i += size
	}
	return dst
}

func appendASCII(dst []byte, c byte) []byte {
	switch c {
	case '"':
		return append(dst, '\\', '"')
	case '\\':
		return append(dst, '\\', '\\')
	case '\n':
		return append(dst, '\\', 'n')
	case '\r':
		return append(dst, '\\', 'r')
	case '\t':
		return append(dst, '\\', 't')
	}
	if c < 0x20 {
		return append(dst, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xf])
	}
	return append(dst, c)
}

// escapedString returns the JSON string content of s.
func escapedString(s string) []byte { return appendEscaped(nil, s) }

// unitEnd returns the end of the encoded unit that starts at i: an escape (2 or 6 bytes) or one
// UTF-8 sequence. An encoded text is a sequence of such units, and a cut is only made between two.
func unitEnd(enc []byte, i int) int {
	if enc[i] == '\\' {
		if i+1 < len(enc) && enc[i+1] == 'u' {
			return min(i+6, len(enc))
		}
		return min(i+2, len(enc))
	}
	_, size := utf8.DecodeRune(enc[i:])
	return i + size
}

// boundaryAtMost is the last unit boundary at or below limit.
func boundaryAtMost(enc []byte, limit int) int {
	last := 0
	for i := 0; i < len(enc); {
		end := unitEnd(enc, i)
		if end > limit {
			break
		}
		last, i = end, end
	}
	return last
}

// cutMarker is the field-level marker "…[cut <n> bytes]" (F-04c 3.1 point 6); it is JSON-safe as
// it stands.
func cutMarker(n int) []byte {
	b := append([]byte("…[cut "), strconv.Itoa(n)...)
	return append(b, " bytes]"...)
}

// cutText cuts an encoded text to at most limit bytes (brief 3.1.9): at a unit boundary, never
// inside an escape, with the marker appended, where n counts the encoded bytes removed; the
// marker counts toward the limit. It returns the text and n (0 when nothing was cut). A limit too
// small for any marker gives the empty text and n = len(enc).
//
// The rule both code bases follow (spec/log/limits.json "cut_rule"): start with n = len(enc);
// keep = the last unit boundary at or below limit − width(marker(n)); repeat with n = len − keep
// until n no longer changes (each round keeps at least as much and stays within the limit,
// because a smaller n never has a wider marker).
func cutText(enc []byte, limit int) ([]byte, int) {
	if len(enc) <= limit {
		return enc, 0
	}
	n := len(enc)
	for {
		room := limit - len(cutMarker(n))
		if room < 0 {
			return nil, len(enc)
		}
		next := len(enc) - boundaryAtMost(enc, room)
		if next == n {
			break
		}
		n = next
	}
	out := make([]byte, 0, limit)
	out = append(out, enc[:len(enc)-n]...)
	return append(out, cutMarker(n)...), n
}
