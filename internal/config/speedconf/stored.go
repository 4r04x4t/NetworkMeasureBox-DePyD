//go:build !router

package speedconf

import (
	"slices"
	"strings"

	"nmb/internal/config/schema"
)

// The general build's box settings (package SETWEB): keys the speed reader types that the web
// page and nmbd --config-set may set besides the web table's, kept in nmbd's own file of its state
// folder (never root's nmb.conf) and put over the merged read by ApplyStored. The router build
// links none of it: its settings stay root's file and the web table.

// CheckStored is the reader's own check of a stored value of name: "" when the reader would take
// it, else the refusal code. A key the reader does not type is unknown_field.
func CheckStored(name, text string) string {
	f, k, ok := storedField(newKeyTable(), name)
	if !ok {
		return CodeUnknownField
	}
	if !noControl(text) || strings.Contains(text, "\n") {
		return string(codeType)
	}
	var scratch Settings
	dropped, err := f.apply(&scratch, text, k)
	switch {
	case err != nil:
		return codeOf(err)
	case dropped > 0: // the reader would drop an item: the page stores only what is used whole
		return CodeItemDropped
	}
	return ""
}

// ReadsStored reports whether the reader types name (so ApplyStored can apply it).
func ReadsStored(name string) bool {
	_, _, ok := storedField(newKeyTable(), name)
	return ok
}

// ApplyStored puts the stored values over s, in name order; a value the reader refuses is left
// out (the stored file was checked when written; the reader stays the last word).
func ApplyStored(s *Settings, vals map[string]string) {
	table := newKeyTable()
	for _, name := range sortedKeys(vals) {
		f, k, ok := storedField(table, name)
		if !ok || !noControl(vals[name]) {
			continue
		}
		_, _ = f.apply(s, vals[name], k) // a refused value changes nothing (field.apply)
	}
}

// storedField is the reader's field and schema row of name.
func storedField(table keyTable, name string) (field, schema.Key, bool) {
	k, ok := table.Lookup(name)
	if !ok {
		return field{}, schema.Key{}, false
	}
	var types []string
	if ct, ok := table.Lookup(connectionTypes); ok {
		types = ct.Allowed
	}
	fields := fieldTable(types)
	i := slices.IndexFunc(fields, func(f field) bool { return f.name == name })
	if i < 0 {
		return field{}, schema.Key{}, false
	}
	return fields[i], k, true
}
