package export

import (
	"bufio"
	"io"
	"strings"
	"unicode/utf8"
)

// Dialect is the form of one CSV file.
type Dialect struct {
	Delimiter byte // ',' or ';'
	BOM       bool // the file starts with the UTF-8 byte order mark (the detailed CSV, for spreadsheets)
}

// Plain is the dialect of the machine CSVs: comma, no byte order mark (RFC 4180).
func Plain() Dialect { return Dialect{Delimiter: ','} }

// Spreadsheet is the dialect of the detailed CSV: semicolon and byte order mark
// (csv_export.py@7b7b05b:296-298).
func Spreadsheet() Dialect { return Dialect{Delimiter: ';', BOM: true} }

const (
	bom         = "\xef\xbb\xbf"
	lineEnd     = "\r\n" // RFC 4180 section 2 rule 1; Python's csv.writer default
	missingMark = "--"   // the "not measured" mark of the detailed CSV: never guarded
	writeBuffer = 32 << 10
)

// Writer writes rows of one CSV file. Text cells go through the cell rule of RT-EXP-1 5.2
// (REQ-CL-0018, KF-0129); number cells come only from this package's formatters. The first
// write error is kept and returned by Flush.
type Writer struct {
	out   *bufio.Writer
	delim byte
	row   []byte
	cells int
	begun bool
	bom   bool
}

// NewWriter returns a Writer on w. A delimiter other than ';' is ','.
func NewWriter(w io.Writer, d Dialect) *Writer {
	delim := byte(',')
	if d.Delimiter == ';' {
		delim = ';'
	}
	return &Writer{out: bufio.NewWriterSize(w, writeBuffer), delim: delim, bom: d.BOM}
}

func (w *Writer) sep() {
	if w.cells > 0 {
		w.row = append(w.row, w.delim)
	}
	w.cells++
}

// Text adds a text cell: any string, from anywhere.
func (w *Writer) Text(s string) {
	w.sep()
	w.row = appendCell(w.row, s)
}

// Number adds a cell made by a formatter of this package; the zero Num is an empty cell.
func (w *Writer) Number(n Num) {
	w.sep()
	w.row = n.appendTo(w.row)
}

// EndRow ends the row with CRLF and hands it to the buffer.
func (w *Writer) EndRow() {
	if !w.begun && w.bom {
		_, _ = w.out.WriteString(bom) // bufio keeps the error; Flush returns it
	}
	w.begun = true
	w.row = append(w.row, lineEnd...)
	_, _ = w.out.Write(w.row)
	w.row, w.cells = w.row[:0], 0
	if cap(w.row) > maxRowKeep {
		w.row = nil
	}
}

// Flush writes everything buffered to the output and returns the first write error.
func (w *Writer) Flush() error { return w.out.Flush() }

// maxCellBytes bounds one text cell: a longer stored text is cut at the last whole character
// before it. No store text is meant to come near it (speedstore lines are at most 4 KiB), but
// the event, target and setup stores are not all bounded yet, and one huge cell must not cost
// the export a multiple of its size (cleaning and quoting can triple it).
const maxCellBytes = 64 << 10

// maxRowKeep is the largest row buffer kept between rows; a larger one is let go.
const maxRowKeep = 256 << 10

// cutText cuts s to at most maxCellBytes bytes without splitting a UTF-8 character.
func cutText(s string) string {
	if len(s) <= maxCellBytes {
		return s
	}
	end := maxCellBytes
	for i := 0; i < utf8.UTFMax && end > 0 && !utf8.RuneStart(s[end]); i++ {
		end--
	}
	return s[:end]
}

// appendCell appends s as one CSV cell (RT-EXP-1 5.2 steps 1-3).
func appendCell(dst []byte, s string) []byte {
	s = cleanText(cutText(s))
	risky := s != missingMark && startsFormula(s)
	if !risky && !needsQuotes(s) {
		return append(dst, s...)
	}
	dst = append(dst, '"')
	if risky {
		dst = append(dst, '\'')
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			dst = append(dst, '"')
		}
		dst = append(dst, s[i])
	}
	return append(dst, '"')
}

// cleanText is step 1: bytes that are not UTF-8 become U+FFFD; C0 controls, DEL, C1 controls,
// U+2028 and U+2029 become a space, so a cell never holds a line break, a tab or an escape.
func cleanText(s string) string {
	if isClean(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + utf8.UTFMax)
	for _, r := range s { // a bad byte reads as U+FFFD
		if isControl(r) {
			r = ' '
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isClean(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if isControl(r) {
			return false
		}
	}
	return true
}

func isControl(r rune) bool {
	return r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0x2028 || r == 0x2029
}

// startsFormula is step 2: the first character after leading spaces is one a spreadsheet reads
// as the start of a formula, in its ASCII or its full-width form (OWASP CSV Injection; tab, CR
// and LF cannot be first after step 1, they are spaces).
func startsFormula(s string) bool {
	s = strings.TrimLeft(s, " ")
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s)
	switch r {
	case '=', '+', '-', '@', '\uff1d', '\uff0b', '\uff0d', '\uff20':
		return true
	}
	return false
}

// needsQuotes is step 3 for a cell that is not risky.
func needsQuotes(s string) bool {
	if s == "" {
		return false
	}
	return s[0] == ' ' || s[len(s)-1] == ' ' || strings.ContainsAny(s, ",;\"")
}
