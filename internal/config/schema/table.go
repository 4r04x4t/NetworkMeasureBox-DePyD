package schema

import (
	"slices"
	"sort"
)

// Table is the loaded key table with its indexes. It is immutable: every method returns copies.
type Table struct {
	keys     []Key
	byName   map[string]int
	sections []Section
	rules    []Rule
	codes    []Code
	lists    map[string][]string
}

// Load builds the table from the generated rows. Call it once and pass the table to whoever
// needs it.
func Load() *Table {
	t := &Table{keys: keyRows(), sections: sectionRows(), rules: ruleRows(), codes: codeRows(), lists: codeLists()}
	t.byName = make(map[string]int, len(t.keys))
	for i, k := range t.keys {
		t.byName[k.Name] = i
	}
	return t
}

// Len is the number of keys.
func (t *Table) Len() int { return len(t.keys) }

// Keys returns every key, sorted by name.
func (t *Table) Keys() []Key {
	out := make([]Key, len(t.keys))
	for i, k := range t.keys {
		out[i] = k.clone()
	}
	return out
}

// Lookup returns the key "<section>.<key>".
func (t *Table) Lookup(name string) (Key, bool) {
	i, ok := t.byName[name]
	if !ok {
		return Key{}, false
	}
	return t.keys[i].clone(), true
}

// Section returns a known or reserved section.
func (t *Table) Section(name string) (Section, bool) {
	i := sort.Search(len(t.sections), func(i int) bool { return t.sections[i].Name >= name })
	if i < len(t.sections) && t.sections[i].Name == name {
		return t.sections[i], true
	}
	return Section{}, false
}

// Sections returns every section, sorted by name.
func (t *Table) Sections() []Section { return slices.Clone(t.sections) }

// Rules returns the cross-key rules in the order of rules.json.
func (t *Table) Rules() []Rule {
	out := make([]Rule, len(t.rules))
	for i, r := range t.rules {
		out[i] = r.clone()
	}
	return out
}

// Code returns a code of codes.json.
func (t *Table) Code(name string) (Code, bool) {
	for _, c := range t.codes {
		if c.Name == name {
			c.Details = slices.Clone(c.Details)
			return c, true
		}
	}
	return Code{}, false
}

// Codes returns every code, sorted by name.
func (t *Table) Codes() []Code {
	out := slices.Clone(t.codes)
	for i := range out {
		out[i].Details = slices.Clone(out[i].Details)
	}
	return out
}

// List returns a code list of codes.json (nil when there is none).
func (t *Table) List(name string) []string { return slices.Clone(t.lists[name]) }
