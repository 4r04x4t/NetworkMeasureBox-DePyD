// Package report writes the lines the spec tools print, so that no text from a spec file or a
// file name (both are repository input, written on package branches) can start a line, add a
// field to the one-line-per-finding output or reach a terminal as a control sequence (brief
// F-07 section 7).
package report

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Field returns s with every character that could break a line of tab-separated fields or act
// on a terminal written as an escape: a backslash as \\, a tab, a line feed and a carriage
// return as \t, \n and \r, every other character that is not graphic (the C0 and C1 controls,
// DEL, the format characters such as the bidirectional overrides, the line and paragraph
// separators, unassigned code points) as \uNNNN or \UNNNNNNNN, and a byte of invalid UTF-8 as
// \xNN. Every other text is kept as it is, so a plain path or message reads the same.
func Field(s string) string {
	if clean(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case !printable(r):
			writeRune(&b, r)
		default:
			b.WriteRune(r)
		}
		i += n
	}
	return b.String()
}

func writeRune(b *strings.Builder, r rune) {
	if r > 0xFFFF {
		fmt.Fprintf(b, `\U%08x`, r)
		return
	}
	fmt.Fprintf(b, `\u%04x`, r)
}

// printable: a graphic character other than a separator of lines or paragraphs (a plain space
// is graphic).
func printable(r rune) bool { return unicode.IsGraphic(r) && r != '\u2028' && r != '\u2029' }

func clean(s string) bool {
	for _, r := range s {
		if r == '\\' || r == utf8.RuneError || !printable(r) {
			return false
		}
	}
	return true
}

// Line joins fields with tabs, each written through Field, and ends the line.
func Line(fields ...string) string {
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = Field(f)
	}
	return strings.Join(out, "\t") + "\n"
}
