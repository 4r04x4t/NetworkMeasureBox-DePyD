package ini

import (
	"slices"
	"strings"
)

// Edit is one line change of a save: set section.key to Value, or remove it.
type Edit struct {
	Section, Key, Value string
	Remove              bool
}

// Apply returns the file text with the edits applied (F-04a 3.10.3): only the lines of the
// edited keys change, every line ends with LF, and an earlier duplicate of an edited key is
// removed. A file that Python's strict parser would refuse (a repeated section, a line before
// the first header, a refused header, a line that is not UTF-8 or too long) is first written in
// the canonical form, which Python reads; normalised reports that. The caller has validated the
// values: Apply writes them as given.
func (d *Doc) Apply(edits []Edit) (text []byte, normalised bool) {
	doc := d
	if d.rewrite {
		doc, normalised = Parse(d.canonical()), true
	}
	return doc.apply(edits), normalised
}

// canonical writes every section once, in first-seen order, with each key's last value.
func (d *Doc) canonical() []byte {
	var b strings.Builder
	for i, sec := range d.order {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("[" + sec + "]\n")
		opts := d.Options(sec)
		slices.SortFunc(opts, func(a, b Option) int { return a.Line - b.Line })
		for _, o := range opts {
			b.WriteString(o.Key + " = " + strings.ReplaceAll(o.Value, "\n", "\n\t") + "\n")
		}
	}
	return []byte(b.String())
}

// apply is the line-preserving edit of a file Python reads.
func (d *Doc) apply(edits []Edit) []byte {
	out := slices.Clone(d.lines)
	drop := make([]bool, len(out))
	after := map[int][]string{} // lines inserted after a raw index
	var tail []string
	newSec := map[string]int{} // section -> index in tail of its header
	for _, e := range edits {
		spans := d.spans[e.Section][e.Key]
		if len(spans) > 0 {
			replaceSpans(out, drop, spans, e)
			continue
		}
		if e.Remove {
			continue
		}
		line := e.Key + " = " + e.Value
		if at, ok := d.sectionEnd(e.Section); ok {
			after[at] = append(after[at], line)
			continue
		}
		tail = addToTail(tail, newSec, e.Section, line)
	}
	return render(out, drop, after, tail)
}

// replaceSpans drops every occurrence of an edited key and, for a set, writes the new line in
// place of the last one (an earlier duplicate goes, so Python's strict parser reads the file).
func replaceSpans(out []string, drop []bool, spans []span, e Edit) {
	for i, s := range spans {
		keep := i == len(spans)-1 && !e.Remove
		for j := s.first; j <= s.last; j++ {
			drop[j] = !(keep && j == s.first)
		}
		if keep {
			out[s.first] = e.Key + " = " + e.Value
		}
	}
}

// addToTail adds a key of a section the file does not have to the text appended at the end.
func addToTail(tail []string, newSec map[string]int, section, line string) []string {
	at, ok := newSec[section]
	if !ok {
		tail = append(tail, "", "["+section+"]", line)
		newSec[section] = len(tail) - 1
		return tail
	}
	tail = slices.Insert(tail, at+1, line)
	for s, i := range newSec {
		if i > at {
			newSec[s] = i + 1
		}
	}
	newSec[section] = at + 1
	return tail
}

// render joins the kept lines, the insertions and the tail; every line ends with LF.
func render(lines []string, drop []bool, after map[int][]string, tail []string) []byte {
	var b strings.Builder
	write := func(s string) { b.WriteString(s + "\n") }
	for _, l := range after[-1] {
		write(l)
	}
	for i, l := range lines {
		if !drop[i] {
			write(l)
		}
		for _, n := range after[i] {
			write(n)
		}
	}
	if b.Len() == 0 && len(tail) > 0 && tail[0] == "" {
		tail = tail[1:]
	}
	for _, l := range tail {
		write(l)
	}
	return []byte(b.String())
}

// sectionEnd is the raw index after which a new key of section goes: the last non-blank line of
// its last block. ok is false when the file has no such section.
func (d *Doc) sectionEnd(section string) (int, bool) {
	last := -1
	for i, h := range d.headers {
		if h.name != section {
			continue
		}
		end := len(d.lines) - 1
		if i+1 < len(d.headers) {
			end = d.headers[i+1].idx - 1
		}
		for end > h.idx && strings.TrimSpace(d.lines[end]) == "" {
			end--
		}
		last = end
	}
	return last, last >= 0
}
