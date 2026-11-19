package redact

import "unicode/utf8"

// replacement is U+FFFD as UTF-8: control characters other than tab and line feed and every
// invalid UTF-8 sequence become it before matching (4.4 point 8; 5.2), so the output is always
// valid UTF-8 and neither an escape sequence nor a stray byte can split a needle.
const replacement = "�"

// sanitize appends src to dst with those replacements. With final false, an incomplete UTF-8
// sequence at the end is left unread; the count of bytes read is returned.
func sanitize(dst, src []byte, final bool) ([]byte, int) {
	i := 0
	for i < len(src) {
		c := src[i]
		if c < utf8.RuneSelf {
			if isControl(c) {
				dst = append(dst, replacement...)
			} else {
				dst = append(dst, c)
			}
			i++
			continue
		}
		if !final && !utf8.FullRune(src[i:]) {
			break
		}
		r, size := utf8.DecodeRune(src[i:])
		if r == utf8.RuneError || isC1(r) {
			dst = append(dst, replacement...)
		} else {
			dst = append(dst, src[i:i+size]...)
		}
		i += size
	}
	return dst, i
}

func isControl(c byte) bool { return (c < 0x20 && c != '\t' && c != '\n') || c == 0x7f }

func isC1(r rune) bool { return r >= 0x80 && r < 0xa0 }

// sanitizeString is sanitize for building needles.
func sanitizeString(s string) string {
	out, _ := sanitize(nil, []byte(s), true)
	return string(out)
}
