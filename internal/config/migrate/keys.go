package migrate

import (
	"sort"

	"nmb/internal/config/schema"
)

// KeyReport says how the keys of a file are read beside the active ones (F-04a 3.4.1, 3.11.2,
// 3.11.3): the canonical key each alias line stands for, and the removed and compat-ignored
// keys that are read, kept in the file and never used.
type KeyReport struct {
	// AliasUsed maps a canonical key to the alias whose value is used because the file has no
	// canonical line; a canonical line always wins (3.11.2, O-F04-143).
	AliasUsed map[string]string
	// AliasIgnored lists alias lines whose canonical key is in the file too.
	AliasIgnored []string
	Removed      []string
	Compat       []string
}

// ClassifyKeys sorts the known keys of a file by their status in the key table.
func ClassifyKeys(tab *schema.Table, v Values) KeyReport {
	r := KeyReport{AliasUsed: map[string]string{}}
	for name := range v {
		k, ok := tab.Lookup(name)
		if !ok {
			continue
		}
		switch k.Status {
		case schema.StatusAlias:
			if _, has := v[k.AliasOf]; has {
				r.AliasIgnored = append(r.AliasIgnored, name)
			} else {
				r.AliasUsed[k.AliasOf] = name
			}
		case schema.StatusRemoved:
			r.Removed = append(r.Removed, name)
		case schema.StatusCompatIgnored:
			r.Compat = append(r.Compat, name)
		}
	}
	sort.Strings(r.AliasIgnored)
	sort.Strings(r.Removed)
	sort.Strings(r.Compat)
	return r
}

// Effective returns the text a canonical key takes from the file: its own line, else the line of
// its alias, else none.
func (r KeyReport) Effective(v Values, canonical string) (string, bool) {
	if s, ok := v[canonical]; ok {
		return s, true
	}
	if alias, ok := r.AliasUsed[canonical]; ok {
		return v[alias], true
	}
	return "", false
}

// AliasesToWrite lists the alias lines a native save of canonical writes beside it (3.11.2):
// every alias while a Python reader of these keys remains, else only an alias the file has.
func AliasesToWrite(tab *schema.Table, v Values, canonical string, pythonReader bool) []string {
	var out []string
	for _, k := range tab.Keys() {
		if k.Status != schema.StatusAlias || k.AliasOf != canonical {
			continue
		}
		if _, has := v[k.Name]; has || pythonReader {
			out = append(out, k.Name)
		}
	}
	return out
}
