package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/specjson"
	"nmb/tools/speccheck/spectree"
)

// codeNoLocalCopy: a code value table outside spec/codes/ (KF-0116: one code list for every
// surface; T-CHK-4).
const codeNoLocalCopy = "nolocalcopies"

// Places of the code lists (F-04b 3.4).
const (
	codesDir      = "spec/codes/"
	codesMetaPath = "spec/meta/codes.schema.json"
)

// noLocalCopyFindings refuses (1) a file that is a code list (meta-schema codes) outside
// spec/codes/, (2) a schema enum that holds every value of a code list, and (3) a table of a
// data file (a list of values, a member of a list of records, or the keys of an object) that
// holds every value of a code list while its schema does not name the list (x-ref-kind or
// x-keys code:<list>): each redefines the list instead of referring to it (brief F-07 2.3:
// "a surface table that redefines a code value instead of referencing it").
func noLocalCopyFindings(r *run) []schema.Finding {
	var out []schema.Finding
	lists := map[string][]string{}
	for _, f := range r.tree.Spec() {
		inCodes := strings.HasPrefix(f.Path, codesDir)
		if f.Meta == codesMetaPath && !inCodes {
			out = append(out, schema.Finding{Code: codeNoLocalCopy, File: f.Path, Msg: "a code list outside spec/codes/"})
		}
		if f.Meta == codesMetaPath && inCodes {
			lists[strings.TrimSuffix(strings.TrimPrefix(f.Path, codesDir), ".json")] = codeValues(f.Value)
		}
	}
	ix := newCodeIndex(lists)
	for _, f := range r.tree.Spec() {
		switch {
		case f.Meta == schema.MetaSchemaPath && f.Path != codesMetaPath:
			out = append(out, enumCopies(f, ix)...)
		case f.Meta != "" && f.Meta != codesMetaPath && r.set.Doc(f.Meta) != nil:
			out = append(out, tableCopies(f, r.validate(f).Refs, ix)...)
		}
	}
	return out
}

// codeValues reads the stored values of a code list (values[].value; the form F-07a assumes for
// F-04b 3.4, see docs/briefs/F-07a-notes.md).
func codeValues(v *specjson.Value) []string {
	var out []string
	if vals := v.Get("values"); vals != nil {
		for _, it := range vals.Items {
			if s := it.Get("value"); s != nil && s.Kind == specjson.String {
				out = append(out, s.Str)
			}
		}
	}
	return out
}

// codeIndex finds the code lists a set of texts holds completely, through the lists each value
// is in, so the work grows with the texts, not with texts times lists.
type codeIndex struct {
	size    map[string]int
	byValue map[string][]string
}

func newCodeIndex(lists map[string][]string) codeIndex {
	ix := codeIndex{size: map[string]int{}, byValue: map[string][]string{}}
	for name, vals := range lists {
		seen := map[string]bool{}
		for _, v := range vals {
			if !seen[v] {
				seen[v] = true
				ix.byValue[v] = append(ix.byValue[v], name)
			}
		}
		ix.size[name] = len(seen)
	}
	return ix
}

// covered returns, sorted, the lists of at least two values whose every value is in texts.
func (ix codeIndex) covered(texts []string) []string {
	seen := map[string]bool{}
	hits := map[string]int{}
	for _, t := range texts {
		if seen[t] {
			continue
		}
		seen[t] = true
		for _, name := range ix.byValue[t] {
			hits[name]++
		}
	}
	var out []string
	for name, n := range hits {
		if n >= 2 && n == ix.size[name] {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func enumCopies(f *spectree.File, ix codeIndex) []schema.Finding {
	out := schema.NewCollector()
	eachEnum(f.Value, nil, func(e *specjson.Value, ptr *specjson.Path) {
		var texts []string
		for _, it := range e.Items {
			if it.Kind == specjson.String {
				texts = append(texts, it.Str)
			}
		}
		for _, name := range ix.covered(texts) {
			addFinding(out, f.Path, ptr, fmt.Sprintf("this enum holds every value of the code list %s: name it with x-ref-kind code:%s", name, name))
		}
	})
	return out.Findings()
}

// eachEnum calls fn for every enum member of every object in the document.
func eachEnum(v *specjson.Value, ptr *specjson.Path, fn func(*specjson.Value, *specjson.Path)) {
	switch v.Kind {
	case specjson.Array:
		for i, it := range v.Items {
			eachEnum(it, ptr.Index(i), fn)
		}
	case specjson.Object:
		for _, m := range v.Members {
			p := ptr.Name(m.Name)
			if m.Name == "enum" && m.Value.Kind == specjson.Array {
				fn(m.Value, p)
			}
			eachEnum(m.Value, p, fn)
		}
	}
}

// recordDepth is how far below each item (or member value) of a table the strings are read as
// columns: a record's member, a member of a record inside it, a pair's position (review round 2,
// N3: [[code, label]] and [{"m": {"code": ...}}] hold a code list as much as [{"code": ...}]).
const recordDepth = 3

// maxTuple: an array inside an item is read by position (a pair, a triple) up to this length; a
// longer one is a list, whose strings are a table of their own (eachValue reaches it).
const maxTuple = 8

// column is one set of texts of a data file that could be a copy of a code list: the strings of
// a list or the member values of an object, the strings at one place inside its items (a member
// of the records, a position of the pairs, a member one level deeper), or the member names of an
// object.
type column struct {
	// place is where inside the items the strings stand (nil: the items themselves), written
	// into the message only for a finding.
	place *specjson.Path
	texts []string
	// vals are the strings (a reference when each was checked against the list); owner is the
	// object whose names are the texts (a reference when its x-keys names the list).
	vals  []*specjson.Value
	owner *specjson.Value
}

func (c column) refersTo(refs map[*specjson.Value]string, registry string) bool {
	if c.owner != nil {
		return refs[c.owner] == registry
	}
	for _, v := range c.vals {
		if refs[v] != registry {
			return false
		}
	}
	return true
}

// describe names the column for a message.
func (c column) describe(names bool) string {
	switch {
	case c.owner != nil:
		return "the member names"
	case c.place != nil:
		return "the " + strconv.Quote(schema.Clip(c.place.String())) + " places of the items"
	case names:
		return "the member values"
	}
	return "the items"
}

func tableCopies(f *spectree.File, refs map[*specjson.Value]string, ix codeIndex) []schema.Finding {
	out := schema.NewCollector()
	eachValue(f.Value, nil, func(v *specjson.Value, ptr *specjson.Path) {
		for _, col := range columns(v) {
			for _, name := range copiedLists(col, refs, ix) {
				addCopy(out, f.Path, ptr, col.describe(v.Kind == specjson.Object), name)
			}
		}
	})
	return out.Findings()
}

// addCopy adds one nolocalcopies finding about a data table.
func addCopy(out *schema.Collector, file string, ptr *specjson.Path, what, name string) {
	addFinding(out, file, ptr, fmt.Sprintf("%s hold every value of the code list %s: refer to it (x-ref-kind or x-keys code:%s) instead of writing it again", what, name, name))
}

// addFinding adds one nolocalcopies finding, its pointer written only when it is kept (Full is
// checked first: a file can hold tens of thousands of copies under a long name).
func addFinding(out *schema.Collector, file string, ptr *specjson.Path, msg string) {
	if out.Full(codeNoLocalCopy, file) {
		out.Add(schema.Finding{Code: codeNoLocalCopy, File: file})
		return
	}
	out.Add(schema.Finding{Code: codeNoLocalCopy, File: file, Pointer: ptr.String(), Msg: msg})
}

// copiedLists: the code lists a column holds completely without referring to them.
func copiedLists(col column, refs map[*specjson.Value]string, ix codeIndex) []string {
	var out []string
	for _, name := range ix.covered(col.texts) {
		if !col.refersTo(refs, "code:"+name) {
			out = append(out, name)
		}
	}
	return out
}

// columns returns the columns of one array or object: the member names of an object, and per
// place inside its items (or member values) the strings found there, down to recordDepth.
func columns(v *specjson.Value) []column {
	var children []*specjson.Value
	var out []column
	switch v.Kind {
	case specjson.Object:
		c := column{owner: v}
		for _, m := range v.Members {
			c.texts = append(c.texts, m.Name)
			children = append(children, m.Value)
		}
		out = append(out, c)
	case specjson.Array:
		children = v.Items
	default:
		return nil
	}
	t := newTable()
	for _, c := range children {
		t.collect(c, 0, 0)
	}
	for _, c := range t.cols {
		out = append(out, *c)
	}
	return out
}

// table gathers the strings of the items of one array or object by their place inside the item.
// A place is an id interned from its parent place and one step, so a member name is hashed once
// where it is written and never copied per string below it (review round 2, N1).
type table struct {
	ids    map[placeStep]int
	cols   []*column
	byID   map[int]int
	places []*specjson.Path
}

type placeStep struct {
	parent int
	name   string
	index  int
	item   bool
}

func newTable() *table {
	return &table{ids: map[placeStep]int{}, byID: map[int]int{}, places: []*specjson.Path{nil}}
}

func (t *table) step(s placeStep) int {
	id, ok := t.ids[s]
	if !ok {
		id = len(t.places)
		parent := t.places[s.parent]
		if s.item {
			t.places = append(t.places, parent.Index(s.index))
		} else {
			t.places = append(t.places, parent.Name(s.name))
		}
		t.ids[s] = id
	}
	return id
}

// collect adds the strings of v at place (0 is the item itself) and below it; the work per item
// is bounded by recordDepth levels of it.
func (t *table) collect(v *specjson.Value, place, depth int) {
	switch v.Kind {
	case specjson.String:
		ci, ok := t.byID[place]
		if !ok {
			ci = len(t.cols)
			t.byID[place] = ci
			t.cols = append(t.cols, &column{place: t.places[place]})
		}
		c := t.cols[ci]
		c.texts, c.vals = append(c.texts, v.Str), append(c.vals, v)
	case specjson.Array:
		if depth < recordDepth && len(v.Items) <= maxTuple {
			for i, it := range v.Items {
				t.collect(it, t.step(placeStep{parent: place, index: i, item: true}), depth+1)
			}
		}
	case specjson.Object:
		if depth < recordDepth {
			for _, m := range v.Members {
				t.collect(m.Value, t.step(placeStep{parent: place, name: m.Name}), depth+1)
			}
		}
	}
}

// eachValue calls fn for every array and object of a value, the value itself included.
func eachValue(v *specjson.Value, ptr *specjson.Path, fn func(*specjson.Value, *specjson.Path)) {
	switch v.Kind {
	case specjson.Array:
		fn(v, ptr)
		for i, it := range v.Items {
			eachValue(it, ptr.Index(i), fn)
		}
	case specjson.Object:
		fn(v, ptr)
		for _, m := range v.Members {
			eachValue(m.Value, ptr.Name(m.Name), fn)
		}
	}
}
