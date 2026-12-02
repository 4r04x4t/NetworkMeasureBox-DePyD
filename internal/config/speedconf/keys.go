package speedconf

//go:generate go run ./gen

import (
	"slices"

	"nmb/internal/config/schema"
)

// keyTable is the generated subset of the schema's key table (keys_gen.go): the rows and the
// names as generated, searched in place. A read builds no index of them (package RT-WEB-2, fix
// round 2: two maps of every row cost more memory at each read than the file itself).
type keyTable struct {
	rows  []schema.Key
	known []string
}

func newKeyTable() keyTable { return keyTable{rows: keyRows(), known: knownNames()} }

// Known reports whether name is a key of the schema (of any reader).
func (t keyTable) Known(name string) bool { return slices.Contains(t.known, name) }

// Lookup is the row of "<section>.<key>".
//
//go:noinline
func (t keyTable) Lookup(name string) (schema.Key, bool) {
	for i := range t.rows {
		if t.rows[i].Name == name {
			return t.rows[i], true
		}
	}
	return schema.Key{}, false
}
