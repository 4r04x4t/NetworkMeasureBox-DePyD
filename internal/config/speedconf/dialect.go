package speedconf

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// The dialect of F-04a 3.2 (Python's configparser with interpolation=None, made tolerant), for
// the sections this reader takes. Lines of other sections are looked at only as far as the
// dialect needs (a header ends a section, an indented line continues a value).

// maxLineBytes: a longer line is ignored (F-04a 3.1, 3.2 point 5).
const maxLineBytes = 64 << 10

// entry is one key as the file gives it: its last value (dupkey: the last counts), the line of
// that value and whether the value went on over more lines.
type entry struct {
	value     string
	line      int
	multiline bool
}

// document is what the dialect read of the wanted sections.
type document struct {
	keys   map[string]map[string]*entry // section -> lowered key -> entry
	issues []Issue
}

// parser is the state of one read.
type parser struct {
	doc     *document
	want    map[string]bool
	section string // the current section ("" before the first header)
	last    *entry // the option a deeper-indented line continues
	indent  int    // the indentation of that option's line
}

// parse reads data with the dialect, keeping the keys of the sections in want.
func parse(data []byte, want map[string]bool) *document {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	p := &parser{doc: &document{keys: map[string]map[string]*entry{}}, want: want}
	for i, raw := range splitLines(data) {
		p.line(i+1, raw)
	}
	return p.doc
}

// splitLines splits at LF, CRLF and CR (F-04a 3.1).
func splitLines(data []byte) [][]byte {
	text := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	text = bytes.ReplaceAll(text, []byte("\r"), []byte("\n"))
	lines := bytes.Split(text, []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func (p *parser) issue(section, key string, line int, code string) {
	if p.want[section] {
		p.doc.issues = append(p.doc.issues, Issue{Section: section, Key: key, Line: line, Code: code})
	}
}

// line handles one line of the file.
func (p *parser) line(n int, raw []byte) {
	switch {
	case len(raw) > maxLineBytes:
		p.issue(p.section, "", n, CodeLineTooLong)
		return
	case !utf8.Valid(raw):
		p.issue(p.section, "", n, CodeEncoding)
		return
	}
	s := string(raw)
	trimmed := strings.TrimSpace(s)
	indent := len(s) - len(strings.TrimLeft(s, " \t"))
	switch {
	case trimmed == "":
		return // a blank line is kept inside a value and dropped at its end
	case trimmed[0] == '#' || trimmed[0] == ';':
		return
	case p.last != nil && indent > p.indent:
		p.last.value += "\n" + trimmed
		p.last.multiline = true
		return
	}
	p.last = nil
	if trimmed[0] == '[' {
		p.header(n, trimmed)
		return
	}
	p.option(n, trimmed, indent)
}

// header handles "[name]" (case sensitive, as written; text after the last "]" is warned).
func (p *parser) header(n int, trimmed string) {
	end := strings.LastIndexByte(trimmed, ']')
	if end < 2 {
		p.issue(p.section, "", n, CodeIgnoredLine)
		return
	}
	p.section = trimmed[1:end]
	if end != len(trimmed)-1 {
		p.issue(p.section, "", n, CodeHeaderTrailingText)
	}
}

// option handles "key = value" or "key: value": the first "=" or ":" is the delimiter.
func (p *parser) option(n int, trimmed string, indent int) {
	at := strings.IndexAny(trimmed, "=:")
	if at < 0 {
		p.issue(p.section, "", n, CodeIgnoredLine)
		return
	}
	key := strings.ToLower(strings.TrimSpace(trimmed[:at]))
	if key == "" {
		p.issue(p.section, "", n, CodeIgnoredLine)
		return
	}
	if p.section == "" {
		return // text before the first header (nosection): not in a wanted section
	}
	if !p.want[p.section] {
		p.last, p.indent = &entry{}, indent // continuations of other sections are skipped too
		return
	}
	sec := p.doc.keys[p.section]
	if sec == nil {
		sec = map[string]*entry{}
		p.doc.keys[p.section] = sec
	}
	if _, dup := sec[key]; dup {
		p.issue(p.section, key, n, CodeDuplicateKey)
	}
	e := &entry{value: strings.TrimSpace(trimmed[at+1:]), line: n}
	sec[key] = e
	p.last, p.indent = e, indent
}
