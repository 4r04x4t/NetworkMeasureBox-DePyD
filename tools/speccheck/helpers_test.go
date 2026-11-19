package main

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/specfs"
)

func TestMain(m *testing.M) { host.Main(m) }

// repoRoot is the repository this package lies in (tests run in the package folder).
const repoRoot = "../.."

// realSpec returns the files the planted trees start from: the repository's spec/kinds.json and
// spec/meta/, so every planted case runs against the real registry and meta-schemas.
func realSpec(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	paths, err := filepath.Glob(filepath.Join(repoRoot, "spec", "meta", "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no spec/meta: %v", err)
	}
	for _, p := range append(paths, filepath.Join(repoRoot, "spec", "kinds.json")) {
		b, err := os.ReadFile(p) // #nosec G304 -- the repository's own spec files, read by a fixed relative path
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(repoRoot, p)
		out[filepath.ToSlash(rel)] = string(b)
	}
	return out
}

// mkTree writes a repository into a new folder: the real spec files, changed by files (path →
// text; an empty text removes the path).
func mkTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	all := realSpec(t)
	for p, s := range files {
		all[p] = s
	}
	for p, s := range all {
		if s == "" {
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// check runs the given checks (all built checks without names) on a folder.
func check(t *testing.T, dir string, checks ...string) []schema.Finding {
	t.Helper()
	repo, err := specfs.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if len(checks) == 0 {
		checks, _ = selectChecks("", "")
	}
	fs, _, err := Check(repo, checks)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func codeSet(fs []schema.Finding) []string {
	var out []string
	for _, f := range fs {
		if !slices.Contains(out, f.Code) {
			out = append(out, f.Code)
		}
	}
	sort.Strings(out)
	return out
}

func dump(fs []schema.Finding) string {
	var b strings.Builder
	for _, f := range fs {
		b.WriteString(f.Code + "\t" + f.File + "\t" + f.Pointer + "\t" + f.Msg + "\n")
	}
	return b.String()
}

// has reports a finding of the code on the file (and, when given, at the pointer).
func has(fs []schema.Finding, code, file string, ptr ...string) bool {
	return slices.ContainsFunc(fs, func(f schema.Finding) bool {
		return f.Code == code && f.File == file && (len(ptr) == 0 || f.Pointer == ptr[0])
	})
}

// codesMeta is a code-list meta-schema in the form F-07a assumes for F-04b 3.4 (values with the
// stored value, the display flag and the key segment); F-04's implementation step writes the
// real one.
const codesMeta = `{"$schema": "meta/schema.schema.json", "type": "object", "additionalProperties": false,
 "required": ["$schema", "format", "values"],
 "properties": {"$schema": {"type": "string", "const": "meta/codes.schema.json"}, "format": {"type": "integer", "const": 1},
  "owner": {"type": "string", "x-maxBytes": 16},
  "values": {"type": "array", "minItems": 1, "maxItems": 1000, "x-sort-by": "value", "items": {"type": "object",
   "additionalProperties": false, "required": ["display", "value"], "properties": {"value": {"type": "string", "x-maxBytes": 64},
   "display": {"type": "boolean"}, "key": {"type": "string", "x-maxBytes": 64}, "desc": {"type": "string", "x-maxBytes": 200}}}}}}`

const boxModes = `{"$schema": "meta/codes.schema.json", "format": 1, "owner": "C-11", "values": [
 {"display": true, "value": "mode_a"}, {"display": true, "value": "mode_b"}, {"display": true, "value": "standalone"}]}`
