package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// vectorFile is the envelope of F-07 4.1 (meta-schema "vector"): one op of one area per file.
type vectorFile struct {
	Schema  string   `json:"$schema"`
	Format  int      `json:"format"`
	Area    string   `json:"area"`
	Op      string   `json:"op"`
	Desc    string   `json:"desc"`
	Vectors []vector `json:"vectors"`
}

type vector struct {
	ID         string          `json:"id"`
	Desc       string          `json:"desc"`
	Req        []string        `json:"req"`
	KF         []string        `json:"kf"`
	Local      []string        `json:"local"`
	PrivateOK  string          `json:"private_ok"`
	Input      json.RawMessage `json:"input"`
	Expect     json.RawMessage `json:"expect"`
	Provenance struct {
		Source string `json:"source"`
		By     string `json:"by"`
		Added  string `json:"added"`
	} `json:"provenance"`
}

func vectorsDir() string { return filepath.Join("..", "..", "..", "spec", "vectors", "config") }

// readVectors decodes every vector file of a group strictly (no unknown member), the files of
// its sub-folders included; the map is keyed by the path below the group without ".json".
func readVectors(t *testing.T, group string) map[string]vectorFile {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(filepath.Join(vectorsDir(), group), func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() && strings.HasSuffix(p, ".json") {
			paths = append(paths, p)
		}
		return err
	})
	if err != nil || len(paths) == 0 {
		t.Fatalf("no vectors in spec/vectors/config/%s: %v", group, err)
	}
	out := map[string]vectorFile{}
	for _, p := range paths {
		data, err := os.ReadFile(p) // #nosec G304 -- a vector file found below spec/vectors/config
		if err != nil {
			t.Fatal(err)
		}
		var f vectorFile
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		checkEnvelope(t, p, f)
		rel, _ := filepath.Rel(filepath.Join(vectorsDir(), group), p)
		out[strings.TrimSuffix(filepath.ToSlash(rel), ".json")] = f
	}
	return out
}

func idRe() *regexp.Regexp { return regexp.MustCompile(`^config\.[a-z]+\.[a-z0-9-]{1,96}$`) }

func checkEnvelope(t *testing.T, path string, f vectorFile) {
	t.Helper()
	if f.Schema != "meta/vector.schema.json" || f.Format != 1 || f.Area != "config" || len(f.Vectors) == 0 {
		t.Errorf("%s: envelope %q %d %q", path, f.Schema, f.Format, f.Area)
	}
	for _, v := range f.Vectors {
		switch {
		case !idRe().MatchString(v.ID) || !strings.HasPrefix(v.ID, "config."+f.Op+"."):
			t.Errorf("%s: id %q is not config.%s.<name>", path, v.ID, f.Op)
		case len(v.Req)+len(v.KF)+len(v.Local) == 0:
			t.Errorf("%s: %s names no requirement, fault or local id", path, v.ID)
		case v.Provenance.Source == "" || v.Provenance.By == "" || v.Provenance.Added == "":
			t.Errorf("%s: %s has no provenance", path, v.ID)
		case len(v.Expect) == 0 || len(v.Input) == 0:
			t.Errorf("%s: %s has no input or expect", path, v.ID)
		}
	}
}

// schemaInput and schemaOutput are the op schema: the rows of the named keys and sections, with
// only the members a vector asserts (compare json, json_subset over the members).
type schemaInput struct {
	Keys     []string `json:"keys"`
	Sections []string `json:"sections"`
}

type schemaOutput struct {
	Output struct {
		Keys     map[string]map[string]any `json:"keys"`
		Sections map[string]map[string]any `json:"sections"`
	} `json:"output"`
}

// TestRequirementVectors runs every req/<id>.json (op schema) against the table: each member a
// vector states for a key or section equals the row of keys.json (brief 2.1: the key-row share
// of each id).
func TestRequirementVectors(t *testing.T) {
	tab := Load()
	for name, f := range readVectors(t, "req") {
		t.Run(name, func(t *testing.T) {
			if f.Op != "schema" || len(f.Vectors) != 1 || !contains(f.Vectors[0].Req, name) {
				t.Fatalf("req/%s.json: one op schema vector naming %s", name, name)
			}
			runSchemaVector(t, tab, f.Vectors[0])
		})
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func runSchemaVector(t *testing.T, tab *Table, v vector) {
	t.Helper()
	var in schemaInput
	var want schemaOutput
	if err := json.Unmarshal(v.Input, &in); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(v.Expect, &want); err != nil {
		t.Fatal(err)
	}
	if got := sortedKeys(want.Output.Keys); !reflect.DeepEqual(got, sortedOrNil(in.Keys)) {
		t.Errorf("%s: output keys %v differ from input keys %v", v.ID, got, in.Keys)
	}
	for name, members := range want.Output.Keys {
		k, ok := tab.Lookup(name)
		if !ok {
			t.Errorf("%s: no key %s", v.ID, name)
			continue
		}
		compareMembers(t, v.ID+" "+name, rowMembers(k), members)
	}
	for name, members := range want.Output.Sections {
		compareMembers(t, v.ID+" ["+name+"]", sectionMembers(tab, name), members)
	}
}

func sortedKeys(m map[string]map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedOrNil(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func compareMembers(t *testing.T, what string, row, want map[string]any) {
	t.Helper()
	for member, w := range want {
		g, ok := row[member]
		if !ok || fmt.Sprint(normal(g)) != fmt.Sprint(normal(w)) {
			t.Errorf("%s: %s is %v, the vector says %v", what, member, g, w)
		}
	}
}

// normal turns a value into the JSON form of keys.json so that both sides compare as text.
func normal(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// rowMembers is a key as the members of keys.json (spec/config/README.md).
func rowMembers(k Key) map[string]any {
	m := map[string]any{"type": k.Type, "class": string(k.Class), "status": string(k.Status), "writers": k.Writers,
		"access_key": k.AccessKey, "empty_allowed": k.EmptyAllowed, "owner": k.Owner}
	opt := map[string]any{"allowed": k.Allowed, "checks": k.Checks, "unknown_items": k.UnknownItems,
		"cidr_form": k.CIDRForm, "default_rule": k.DefaultRule, "alias_of": k.AliasOf}
	for name, v := range opt {
		if !reflect.ValueOf(v).IsZero() {
			m[name] = v
		}
	}
	if k.HasDefault {
		m["default"] = k.Default
	}
	if k.HasFailsafe {
		m["failsafe"] = k.Failsafe
	}
	addBounds(m, k)
	if len(k.Aliases) > 0 {
		aliases := map[string]string{}
		for _, a := range k.Aliases {
			aliases[a.From] = a.To
		}
		m["aliases"] = aliases
	}
	if len(k.Alternatives) > 0 {
		var alts []map[string]string
		for _, a := range k.Alternatives {
			alts = append(alts, map[string]string{"word": a.Word, "means": a.Means})
		}
		m["alternatives"] = alts
	}
	return m
}

func addBounds(m map[string]any, k Key) {
	if k.Min.Set {
		m["min"] = k.Min.Value
	}
	if k.Max.Set {
		m["max"] = k.Max.Value
	}
	for name, n := range map[string]int{"maxlen": k.MaxLen, "minlen": k.MinLen, "maxitems": k.MaxItems, "minitems": k.MinItems} {
		if n != 0 {
			m[name] = n
		}
	}
}

func sectionMembers(tab *Table, name string) map[string]any {
	s, ok := tab.Section(name)
	if !ok {
		return map[string]any{}
	}
	n := 0
	for _, k := range tab.Keys() {
		if k.Section == name {
			n++
		}
	}
	return map[string]any{"reserved": s.Reserved, "keys": n, "owner": s.Owner}
}
