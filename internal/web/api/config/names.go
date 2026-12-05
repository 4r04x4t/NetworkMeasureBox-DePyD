//go:build !router

package config

import (
	"errors"
	"slices"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
)

// The name map (brief S-02 5.4): API member name <-> web table field <-> F-04a key. Nothing of it
// is written by hand: the field's key is what the WebTable's own Encode writes for that field
// alone, and the member name is the key's api_name in spec/config/keys.json (schema.Load is
// generated from it). A web key without an api_name is served under its F-04a name (for example
// speedtest.daily_data_limit_mb) until keys.json names it: TestS02d_NamesFromKeysJSON lists
// those keys, so the fallback cannot grow unseen.

// entry is one web key.
type entry struct {
	form    string // the WebTable field
	key     string // the F-04a key, section.key
	api     string // the member name
	alias   string // keys.json's api_aliases[0], "" when none
	typ     string // the F-04a type (int, port, float, bool, enum, host, ...)
	allowed []string
	// personal: the value is personal data (never in a log line; shown to the owner only)
	personal bool
}

// names is the map of one build.
type names struct {
	web       []entry           // in the table's order
	forbidden map[string]string // API name or alias of a key the web may not write -> its key
}

// allow drops key from the forbidden names: a group writes it.
func (n names) allow(key string) {
	for name, k := range n.forbidden {
		if k == key {
			delete(n.forbidden, name)
		}
	}
}

// buildNames makes the map; an error is a build fault (a web field without a key row, a key
// with more than one alias, a name used twice).
func buildNames(t *speedconf.WebTable, keys *schema.Table) (names, error) {
	n := names{forbidden: map[string]string{}}
	forms := t.Fields()
	if len(forms) == 0 {
		return n, errors.New("web/api/config: the web table is empty")
	}
	seen := map[string]bool{}
	for i, form := range forms {
		e, err := webEntry(t, keys, len(forms), i, form)
		if err != nil {
			return n, err
		}
		for _, name := range []string{e.api, e.alias} {
			if name != "" && seen[name] {
				return n, errors.New("web/api/config: member name used twice: " + name)
			}
			seen[name] = true
		}
		n.web = append(n.web, e)
	}
	n.forbidden = forbiddenNames(n.web, keys, seen)
	return n, nil
}

// webEntry is the entry of web field i: its key row must exist, have at most one alias and be
// writable from the web.
func webEntry(t *speedconf.WebTable, keys *schema.Table, count, i int, form string) (entry, error) {
	key, err := keyOfField(t, count, i)
	if err != nil {
		return entry{}, err
	}
	k, ok := keys.Lookup(key)
	if !ok || len(k.APIAliases) > 1 {
		return entry{}, errors.New("web/api/config: no single key row for field " + form)
	}
	if err := webWritable(k); err != nil {
		return entry{}, err
	}
	e := entry{form: form, key: key, api: k.APIName, typ: k.Type, allowed: slices.Clone(k.Allowed)}
	if e.api == "" {
		e.api = key // pending api_name in keys.json
	}
	if len(k.APIAliases) == 1 {
		e.alias = k.APIAliases[0]
	}
	return e, nil
}

// forbiddenNames maps every name of a key not on the web form (its F-04a name too, M6, and its API
// names and aliases) to the key, unless a web entry uses the name.
func forbiddenNames(webEntries []entry, keys *schema.Table, seen map[string]bool) map[string]string {
	out := map[string]string{}
	web := map[string]bool{}
	for _, e := range webEntries {
		web[e.key] = true
	}
	for _, k := range keys.Keys() {
		if web[k.Name] {
			continue
		}
		for _, name := range append([]string{k.Name, k.APIName}, k.APIAliases...) {
			if name != "" && !seen[name] {
				out[name] = k.Name
			}
		}
	}
	return out
}

// keyOfField is the F-04a key of field i: the one "[section]" and "key = value" the table's
// Encode writes when only that field's value comes from the web.
func keyOfField(t *speedconf.WebTable, count, i int) (string, error) {
	view := make([]speedconf.WebValue, count)
	view[i] = speedconf.WebValue{Value: "x", Source: speedconf.SourceWeb}
	lines := strings.Split(strings.TrimSuffix(string(t.Encode(view)), "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "[") || !strings.HasSuffix(lines[0], "]") {
		return "", errors.New("web/api/config: the web table encodes a field in an unknown form")
	}
	key, _, ok := strings.Cut(lines[1], " = ")
	if !ok || key == "" {
		return "", errors.New("web/api/config: the web table encodes a field in an unknown form")
	}
	return lines[0][1:len(lines[0])-1] + "." + key, nil
}

// webWritable refuses a web key the page must never write (SETTINGS-ALL, fail closed): a secret
// (never sent back, so never edited here), an access key (the page would widen or narrow its own
// reach: root's file or the CLI only), a key whose change needs the timed confirm of F-04a 3.10.5
// (not built on the general build yet) and a key that is not active.
func webWritable(k schema.Key) error {
	switch {
	case k.Class == schema.ClassSecret, k.AccessKey, k.Confirm != "none", k.Status != schema.StatusActive:
		return errors.New("web/api/config: " + k.Name + " may not be written from the web page")
	}
	return nil
}
