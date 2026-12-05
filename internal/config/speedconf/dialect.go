package speedconf

import (
	"bufio"
	"bytes"
	"errors"
	"io"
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
	// lost is the first line of the whole file that the dialect dropped, or the first header
	// that names a wanted section in another spelling (package M-04b round 2): what stood there
	// is not known, so a reader that must fail closed can.
	lost *Issue
	// sum is the FNV-1a hash (64 bit) of the bytes read.
	sum uint64
	// telegramSecret: [telegram] names token or allowed_chat_ids (the presence only; the value
	// is never kept: package RT-BOT-1, brief D2).
	telegramSecret bool
}

// The FNV-1a constants (64 bit).
const (
	fnvOffset uint64 = 14695981039346656037
	fnvPrime  uint64 = 1099511628211
)

//go:noinline
func (d *document) hash(b []byte) {
	h := d.sum
	for _, c := range b {
		h = (h ^ uint64(c)) * fnvPrime
	}
	d.sum = h
}

// parser is the state of one read.
type parser struct {
	doc     *document
	want    map[string]bool
	section string // the current section ("" before the first header)
	last    *entry // the option a deeper-indented line continues; nil: none, or not kept
	cont    bool   // an option line is open (also one of a section not kept)
	indent  int    // the indentation of that option's line
	// strict: a header of a section that is not wanted is a lost line (the web's override, which
	// is taken whole or not at all: overlay.go)
	strict bool
	// stop: the strict parse has refused the file (its first dropped or continued line); the
	// rest is not read, so no hostile override costs a join per continuation line (R3-1)
	stop bool
}

// errTooBig: the stream was longer than the file may be.
var errTooBig = errors.New("speedconf: file over its limit")

// parse reads the file with the dialect from r, which gives at most maxFileBytes+1 bytes,
// keeping the keys of the sections in want. It reads line by line (round 2, F7): what it keeps is
// the speed keys' values, whatever the file holds besides.
func parse(r io.Reader, want map[string]bool) (*document, error) {
	return parseWith(r, want, maxLineBytes, false)
}

// parseWith is parse with a line buffer of lineMax bytes (a file that cannot be longer needs no
// larger one) and the strict rule of the web's override.
func parseWith(r io.Reader, want map[string]bool, lineMax int, strict bool) (*document, error) {
	p := &parser{doc: &document{keys: map[string]map[string]*entry{}, sum: fnvOffset}, want: want, strict: strict}
	br := bufio.NewReaderSize(r, lineMax+1)
	total, n, first := 0, 0, true
	for {
		chunk, err := br.ReadSlice('\n')
		total += len(chunk)
		if total > maxFileBytes {
			return nil, errTooBig
		}
		p.doc.hash(chunk)
		if first {
			chunk, first = bytes.TrimPrefix(chunk, []byte("\xef\xbb\xbf")), false
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			n++
			p.issue(p.section, "", n, CodeLineTooLong)
			if p.stop {
				return p.doc, nil
			}
			if total, err = p.skipLine(br, total); err != nil {
				return p.end(err)
			}
			continue
		case err != nil && !errors.Is(err, io.EOF):
			return nil, err
		}
		n = p.lines(n, chunk)
		if err != nil || p.stop {
			return p.doc, nil
		}
	}
}

func (p *parser) end(err error) (*document, error) {
	if errors.Is(err, io.EOF) {
		return p.doc, nil
	}
	return nil, err
}

// skipLine reads the rest of a line that is too long.
func (p *parser) skipLine(br *bufio.Reader, total int) (int, error) {
	for {
		chunk, err := br.ReadSlice('\n')
		p.doc.hash(chunk)
		total += len(chunk)
		if total > maxFileBytes {
			return total, errTooBig
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return total, err
		}
	}
}

// lines handles one chunk up to and with its LF: a CR alone ends a line too (F-04a 3.1), a CRLF
// is one line end. It returns the number of the last line.
func (p *parser) lines(n int, chunk []byte) int {
	chunk = bytes.TrimSuffix(chunk, []byte("\n"))
	chunk = bytes.TrimSuffix(chunk, []byte("\r"))
	for {
		n++
		line, rest, cr := bytes.Cut(chunk, []byte("\r"))
		p.line(n, line)
		if !cr || p.stop {
			return n
		}
		chunk = rest
	}
}

func (p *parser) issue(section, key string, line int, code string) {
	if key == "" && code != CodeHeaderTrailingText {
		p.lose(section, line, code) // a dropped line, in whatever section
	}
	if p.want[section] || keptAlone(section, key) {
		p.doc.issues = append(p.doc.issues, Issue{Section: section, Key: key, Line: line, Code: code})
	}
	p.stop = p.stop || p.strict // the override is refused at its first issue
}

// lose notes the first line whose content is not known to the reader.
func (p *parser) lose(section string, line int, code string) {
	if p.doc.lost == nil {
		p.doc.lost = &Issue{Section: section, Line: line, Code: code}
	}
	p.stop = p.strict
}

// wantedSpelling reports whether name is a wanted section written in another case or with
// spaces around it: "[Speedtest]" is another section to the dialect, and its keys are not read.
func (p *parser) wantedSpelling(name string) bool {
	return !p.want[name] && p.want[strings.ToLower(strings.TrimSpace(name))]
}

// swallowedHeader reports whether a continuation line is the header of a wanted section (in any
// spelling): indented deeper than the option before it, the dialect takes it for that option's
// value, and the section's keys land in the section before.
func (p *parser) swallowedHeader(trimmed []byte) bool {
	end := bytes.LastIndexByte(trimmed, ']')
	if trimmed[0] != '[' || end < 2 {
		return false
	}
	name := string(trimmed[1:end])
	return p.want[name] || p.wantedSpelling(name)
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
	trimmed := bytes.TrimSpace(raw)
	indent := len(raw) - len(bytes.TrimLeft(raw, " \t"))
	switch {
	case len(trimmed) == 0:
		return // a blank line is kept inside a value and dropped at its end
	case trimmed[0] == '#' || trimmed[0] == ';':
		return
	case p.cont && indent > p.indent && p.strict:
		// the web's override takes no continued value: refused here, before any join
		code := CodeMultiline
		if p.swallowedHeader(trimmed) {
			code = CodeIgnoredLine
		}
		p.lose(p.section, n, code)
		return
	case p.cont && indent > p.indent:
		if p.swallowedHeader(trimmed) {
			p.lose(p.section, n, CodeIgnoredLine)
		}
		if p.last != nil {
			p.last.value += "\n" + string(trimmed)
			p.last.multiline = true
		}
		return
	}
	p.last, p.cont = nil, false
	if trimmed[0] == '[' {
		p.header(n, trimmed)
		return
	}
	p.option(n, trimmed, indent)
}

// header handles "[name]" (case sensitive, as written; text after the last "]" is warned).
func (p *parser) header(n int, trimmed []byte) {
	end := bytes.LastIndexByte(trimmed, ']')
	if end < 2 {
		p.issue(p.section, "", n, CodeIgnoredLine)
		return
	}
	p.section = string(trimmed[1:end])
	if p.wantedSpelling(p.section) {
		p.lose(p.section, n, CodeSectionName)
	}
	if p.strict && !p.want[p.section] {
		p.lose(p.section, n, CodeUnknownKey)
	}
	if end != len(trimmed)-1 {
		p.issue(p.section, "", n, CodeHeaderTrailingText)
	}
}

// option handles "key = value" or "key: value": the first "=" or ":" is the delimiter.
func (p *parser) option(n int, trimmed []byte, indent int) {
	at := bytes.IndexAny(trimmed, "=:")
	if at < 0 || len(bytes.TrimSpace(trimmed[:at])) == 0 {
		p.issue(p.section, "", n, CodeIgnoredLine)
		return
	}
	p.cont, p.indent = true, indent
	if p.section == "" {
		p.lose("", n, CodeIgnoredLine) // an option before the first header belongs to no section
	}
	// of [web], enabled and actions are kept; of [telegram], enabled (speedconf.go). The web
	// page's own file (strict) has neither section.
	alone := aloneSection(p.section) && !p.strict
	if p.section == "" || (!p.want[p.section] && !alone) {
		return // text before the first header, or a section not kept (its continuations too)
	}
	key := strings.ToLower(string(bytes.TrimSpace(trimmed[:at])))
	if alone && !keptAlone(p.section, key) {
		// another reader's key; of [telegram]'s two secret keys only the presence is noted
		p.doc.telegramSecret = p.doc.telegramSecret || (p.section == telegramSection && telegramSecretKey(key))
		return
	}
	if p.strict && webPlace(p.section+"."+key) < 0 {
		p.lose(p.section, n, CodeUnknownKey) // not a key the page may set: refused before it is kept
		return
	}
	p.keep(key, string(bytes.TrimSpace(trimmed[at+1:])), n)
}

// keep stores key = value of line n in the current section; a key seen before is an issue and
// the later value wins.
func (p *parser) keep(key, value string, n int) {
	sec := p.doc.keys[p.section]
	if sec == nil {
		sec = map[string]*entry{}
		p.doc.keys[p.section] = sec
	}
	if _, dup := sec[key]; dup {
		p.issue(p.section, key, n, CodeDuplicateKey)
	}
	e := &entry{value: value, line: n}
	sec[key] = e
	p.last = e
}
