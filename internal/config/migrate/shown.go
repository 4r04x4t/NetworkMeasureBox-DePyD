package migrate

import (
	"strconv"
	"strings"
)

// maxShownBytes is the most of an outside text a notice shows (O-F04-136).
const maxShownBytes = 64

// shownText is an outside text as a notice parameter shows it, by the rule of O-F04-136 (C-03's
// escaping, applied here until C-03's function exists): invalid UTF-8 as U+FFFD; C0, C1, DEL,
// U+2028, U+2029 and the bidi controls as \u{hex}; at most 64 bytes, cut before a character or
// an escape that would not fit whole.
func shownText(s string) string {
	var b strings.Builder
	for _, r := range strings.ToValidUTF8(s, "�") {
		part := string(r)
		if mustEscape(r) {
			part = `\u{` + strconv.FormatInt(int64(r), 16) + `}`
		}
		if b.Len()+len(part) > maxShownBytes {
			break
		}
		b.WriteString(part)
	}
	return b.String()
}

func mustEscape(r rune) bool {
	switch {
	case r <= 0x1f || (r >= 0x7f && r <= 0x9f):
		return true
	case r == 0x2028 || r == 0x2029 || r == 0x061c || r == 0x200e || r == 0x200f:
		return true
	case (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
		return true
	}
	return false
}

// ShownText is the escaped form of a section or key name from a file for logs, status and
// answers (O-F04-136).
func ShownText(s string) string { return shownText(s) }
