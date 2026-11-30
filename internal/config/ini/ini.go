// Package ini is the tolerant reader of the nmb.conf dialect (F-04a 3.2; brief C-01 3.1, 5.1):
// Python's configparser with interpolation off, made so that it never fails. A line the dialect
// cannot take is dropped with an issue and its 3.9.1 code; everything else is read as Python
// reads it. The package is pure: it does no I/O.
package ini

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// Limits of the reader (F-04a 3.1, 3.2 point 5).
const (
	// MaxLineBytes: a longer line is dropped (line_too_long).
	MaxLineBytes = 64 << 10
	// DefaultSection is configparser's special section: here an ordinary unknown one, warned.
	DefaultSection = "DEFAULT"
)

// The reader's codes (spec/config/codes.json).
const (
	CodeBOM          = "bom_removed"
	CodeEncoding     = "encoding"
	CodeLineTooLong  = "line_too_long"
	CodeIgnoredLine  = "ignored_line"
	CodeTrailingText = "header_trailing_text"
	CodeDuplicate    = "duplicate"
	CodeDefault      = "default_section"
)

// Issue is one finding of the reader: the 1-based line, the section and key it belongs to
// (either may be ""), and the code. It never holds a value.
type Issue struct {
	Line         int
	Section, Key string
	Code         string
}

// Option is one "key = value" as read: the last value of a key counts (a duplicate is warned).
// First and Last are the 0-based indices of its first and last raw line (a multi-line value
// spans several). Line is the 1-based line of the key.
type Option struct {
	Section, Key, Value string
	Line                int
	First, Last         int
	Multiline           bool
}

// span is one occurrence of an option in the file (duplicates included).
type span struct{ first, last int }

// header is one section header line.
type header struct {
	name string
	idx  int
}

// Doc is a read file: its raw lines (without line ends), the options, the headers and the
// issues. It is immutable once Parse returns.
type Doc struct {
	lines    []string
	opts     map[string]map[string]*Option // section -> lowered key -> option
	order    []string                      // sections in first-seen order
	spans    map[string]map[string][]span  // every occurrence of each key
	headers  []header
	issues   []Issue
	rewrite  bool // the file holds something Python's strict parser refuses
	sections map[string]int
	entries  []Entry // one per raw line, the tokenizer's view (shared with masking, F-04a 3.7.3)
}

// Parse reads text. It never fails.
func Parse(text []byte) *Doc {
	d := &Doc{
		opts:     map[string]map[string]*Option{},
		spans:    map[string]map[string][]span{},
		sections: map[string]int{},
	}
	if rest, ok := bytes.CutPrefix(text, []byte("\xef\xbb\xbf")); ok {
		text = rest
		d.issues = append(d.issues, Issue{Line: 1, Code: CodeBOM})
	}
	p := parser{d: d}
	for i, raw := range splitLines(text) {
		d.lines = append(d.lines, raw)
		d.entries = append(d.entries, Entry{Kind: KindIgnored, Line: i + 1})
		p.line(i, raw)
	}
	p.flush()
	return d
}

// splitLines splits on LF, CRLF and a lone CR (F-04a 3.1); a final line end gives no empty line.
func splitLines(text []byte) []string {
	s := strings.ReplaceAll(string(text), "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// parser is the state of one read.
type parser struct {
	d        *Doc
	section  string // "" before the first header
	ignoring bool   // after a refused header, up to the next valid one (O-F04-132)
	last     *Option
	lastKey  string
	cont     bool
	indent   int
	parts    []string // continuation lines of last, joined once (a long value stays linear)
}

// flush sets the open value's continuation lines.
func (p *parser) flush() {
	if p.last != nil && len(p.parts) > 0 {
		p.last.Value += "\n" + strings.Join(p.parts, "\n")
	}
	p.parts = p.parts[:0]
}

func (p *parser) issue(idx int, key, code string) {
	p.d.issues = append(p.d.issues, Issue{Line: idx + 1, Section: p.section, Key: key, Code: code})
}

func (p *parser) line(idx int, raw string) {
	switch {
	case len(raw) > MaxLineBytes:
		p.issue(idx, "", CodeLineTooLong)
		p.d.rewrite = true
		return
	case !utf8.ValidString(raw):
		p.issue(idx, "", CodeEncoding)
		p.d.rewrite = true
		return
	}
	trimmed := strings.TrimSpace(raw)
	indent := len(raw) - len(strings.TrimLeft(raw, " \t"))
	switch {
	case trimmed == "", trimmed[0] == '#', trimmed[0] == ';':
		p.d.entries[idx].Kind = KindComment
		return // blank lines and comments; a blank line does not end a value
	case p.cont && indent > p.indent:
		p.d.entries[idx] = Entry{Kind: KindContinuation, Line: idx + 1, Section: p.section, Key: p.lastKey}
		p.continuation(idx, trimmed)
		return
	}
	p.flush()
	p.last, p.cont = nil, false
	if trimmed[0] == '[' && p.header(idx, trimmed) {
		return
	}
	if p.ignoring {
		p.issue(idx, "", CodeIgnoredLine)
		p.d.rewrite = true
		return
	}
	p.option(idx, trimmed, indent)
}

// continuation adds a deeper-indented line to the open value.
func (p *parser) continuation(idx int, trimmed string) {
	if p.last == nil {
		return // a value of a key that is not kept
	}
	p.parts = append(p.parts, trimmed)
	p.last.Multiline = true
	p.last.Last = idx
	s := p.d.spans[p.section][p.lastKey]
	s[len(s)-1].last = idx
}

// header takes "[name]" (case sensitive; text after the last "]" is warned). It reports whether
// the line was a header line at all; "[]" is refused and starts an ignored stretch.
func (p *parser) header(idx int, trimmed string) bool {
	end := strings.LastIndexByte(trimmed, ']')
	if end < 0 {
		return false // "[a = b" is no header: Python reads it as an option line
	}
	if end < 2 {
		p.issue(idx, "", CodeIgnoredLine)
		p.ignoring, p.d.rewrite = true, true
		return true
	}
	p.ignoring = false
	p.section = trimmed[1:end]
	p.d.entries[idx] = Entry{Kind: KindHeader, Line: idx + 1, Section: p.section}
	if end != len(trimmed)-1 {
		p.issue(idx, "", CodeTrailingText)
	}
	if p.section == DefaultSection {
		p.issue(idx, "", CodeDefault)
	}
	if _, seen := p.d.sections[p.section]; seen {
		p.issue(idx, "", CodeDuplicate)
		p.d.rewrite = true
	} else {
		p.d.sections[p.section] = len(p.d.order)
		p.d.order = append(p.d.order, p.section)
	}
	p.d.headers = append(p.d.headers, header{name: p.section, idx: idx})
	return true
}

// option takes "key = value" or "key: value": the first "=" or ":" is the delimiter.
func (p *parser) option(idx int, trimmed string, indent int) {
	at := strings.IndexAny(trimmed, "=:")
	if at < 0 || strings.TrimSpace(trimmed[:at]) == "" || p.section == "" {
		p.issue(idx, "", CodeIgnoredLine)
		p.d.rewrite = true // Python's strict parser refuses the line
		return
	}
	key := strings.ToLower(strings.TrimSpace(trimmed[:at]))
	sec := p.d.opts[p.section]
	if sec == nil {
		sec = map[string]*Option{}
		p.d.opts[p.section] = sec
		p.d.spans[p.section] = map[string][]span{}
	}
	if _, dup := sec[key]; dup {
		p.issue(idx, key, CodeDuplicate)
	}
	p.d.entries[idx] = Entry{Kind: KindOption, Line: idx + 1, Section: p.section, Key: key,
		Value: strings.TrimSpace(trimmed[at+1:])}
	o := &Option{Section: p.section, Key: key, Value: strings.TrimSpace(trimmed[at+1:]), Line: idx + 1, First: idx, Last: idx}
	sec[key] = o
	p.d.spans[p.section][key] = append(p.d.spans[p.section][key], span{first: idx, last: idx})
	p.last, p.lastKey, p.cont, p.indent = o, key, true, indent
}

// Issues returns the reader's findings in line order.
func (d *Doc) Issues() []Issue { return append([]Issue(nil), d.issues...) }

// Sections returns the sections in first-seen order.
func (d *Doc) Sections() []string { return append([]string(nil), d.order...) }

// Get returns the option section.key.
func (d *Doc) Get(section, key string) (Option, bool) {
	o, ok := d.opts[section][key]
	if !ok {
		return Option{}, false
	}
	return *o, true
}

// Options returns the options of a section, in no fixed order.
func (d *Doc) Options(section string) []Option {
	out := make([]Option, 0, len(d.opts[section]))
	for _, o := range d.opts[section] {
		out = append(out, *o)
	}
	return out
}

// Kind is what the tokenizer made of one raw line.
type Kind int

// The line kinds. KindIgnored is a line the reader drops with an issue.
const (
	KindIgnored Kind = iota
	KindComment
	KindHeader
	KindOption
	KindContinuation
)

// Entry is the tokenizer's view of one raw line: its kind, the 1-based line, the section, and
// for an option its lowered key and the value of its first line; a continuation names the key
// it belongs to. Masking walks these, so it sees every key line exactly as the reader does.
type Entry struct {
	Kind         Kind
	Line         int
	Section, Key string
	Value        string
}

// Entries returns one entry per raw line, in line order.
func (d *Doc) Entries() []Entry { return append([]Entry(nil), d.entries...) }
