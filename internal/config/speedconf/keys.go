package speedconf

//go:generate go run ./gen

import "nmb/internal/config/schema"

// keyTable is the generated subset of the schema's key table (keys_gen.go).
type keyTable struct {
	rows  map[string]schema.Key
	known map[string]bool
}

// newKeyTable indexes keyRows and knownNames.
func newKeyTable() keyTable {
	t := keyTable{rows: map[string]schema.Key{}, known: map[string]bool{}}
	for _, k := range keyRows() {
		t.rows[k.Name] = k
	}
	for _, n := range knownNames() {
		t.known[n] = true
	}
	return t
}

// Known reports whether name is a key of the schema (of any reader).
func (t keyTable) Known(name string) bool { return t.known[name] }

// Lookup is the row of "<section>.<key>".
func (t keyTable) Lookup(name string) (schema.Key, bool) {
	k, ok := t.rows[name]
	return k, ok
}
