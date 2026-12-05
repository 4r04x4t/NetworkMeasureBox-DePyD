//go:build !router

package llmbundle

import (
	"fmt"
	"strings"
)

// Markdown helpers: every value from the box or the network is data, so it is kept on its line
// and cannot open a table cell, a code span or a heading of its own.

const (
	notAvailable = "not available: "
	notMeasured  = "not measured"
	dash         = "--"
)

// na is the line of a part that could not be read.
func na(reason string) string { return "- " + notAvailable + reason }

// flat keeps a value on one line: control characters become spaces.
func flat(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

// cell is a value for a table cell.
func cell(s string) string {
	s = strings.TrimSpace(flat(s))
	if s == "" {
		return dash
	}
	return strings.ReplaceAll(s, "|", "/")
}

// code is a value as an inline code span.
func code(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(flat(s), "`", "'"))
	if s == "" {
		return dash
	}
	return "`" + s + "`"
}

// row is one table row of cells already formatted.
func row(cells ...string) string { return "| " + strings.Join(cells, " | ") + " |" }

// header is a table head with its alignment row.
func header(cols ...string) []string {
	al := make([]string, len(cols))
	for i := range al {
		al[i] = ":---"
	}
	return []string{row(cols...), row(al...)}
}

// fenced is text in a code block; a fence inside the text is broken up.
func fenced(lang, text string) []string {
	text = strings.ReplaceAll(text, "```", "'''")
	return []string{"```" + lang, text, "```"}
}

// ms formats microseconds as milliseconds; nil is not measured.
func ms(us *int64, prec int) string {
	if us == nil {
		return dash
	}
	return fmt.Sprintf("%.*f ms", prec, float64(*us)/1000)
}

// bounded cuts lines to max bytes in all, with a mark.
func bounded(lines []string, max int) []string {
	n := 0
	for i, l := range lines {
		n += len(l) + 1
		if n > max {
			return append(lines[:i:i], "- … (section cut at its size limit)")
		}
	}
	return lines
}
