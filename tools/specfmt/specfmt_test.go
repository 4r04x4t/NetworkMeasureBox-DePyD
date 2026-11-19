package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

const repoRoot = "../.."

// tree writes a repository with the real spec/kinds.json and spec/meta/ and the given files.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	metas, _ := filepath.Glob(filepath.Join(repoRoot, "spec", "meta", "*.json"))
	for _, p := range append(metas, filepath.Join(repoRoot, "spec", "kinds.json")) {
		b, err := os.ReadFile(p) // #nosec G304 -- the repository's own spec files, read by a fixed relative path
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(repoRoot, p)
		files[filepath.ToSlash(rel)] = string(b)
	}
	for p, s := range files {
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

func fmtRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

// orderMeta has an x-order record, an x-sort-by list and a scalar list.
const orderMeta = `{"$schema": "meta/schema.schema.json", "type": "object", "additionalProperties": false,
 "properties": {"$schema": {"type": "string"}, "format": {"type": "integer"},
  "line": {"type": "object", "additionalProperties": false, "x-order": ["ts", "level", "msg"],
   "properties": {"ts": {"type": "integer"}, "level": {"type": "string"}, "msg": {"type": "string"}}},
  "rows": {"type": "array", "x-sort-by": "id", "items": {"type": "object", "additionalProperties": false, "required": ["id"],
   "properties": {"id": {"type": "string"}, "n": {"type": "number"}}}},
  "tags": {"type": "array", "items": {"type": "string"}}}}`

const plantedIn = "{\"$schema\": \"meta/order.schema.json\",\r\n \"tags\": [\"b\", \"a\"],  \n" +
	" \"rows\": [{\"n\": 1E2, \"id\": \"z\"}, {\"id\": \"a\", \"n\": 0.50}],\n" +
	" \"line\": {\"msg\": \"tab\\there \\u00e9 \\\"q\\\" \\\\ \\u001f\", \"level\": \"info\", \"ts\": 1700000000000},\n \"format\": 1}"

const plantedWant = `{
  "$schema": "meta/order.schema.json",
  "format": 1,
  "line": {
    "ts": 1700000000000,
    "level": "info",
    "msg": "tab\there ` + "\u00e9" + ` \"q\" \\ \u001f"
  },
  "rows": [
    {
      "id": "a",
      "n": 0.5
    },
    {
      "id": "z",
      "n": 100
    }
  ],
  "tags": ["b", "a"]
}
`

// T-FMT-1: every rule of F-04.md 1.3 point 2 on a planted file (sorting, x-order, x-sort-by,
// one-line scalar arrays as written, escaping, numbers, LF, final newline, no trailing white
// space), -check lists the file and changes nothing, the rewrite gives the canonical bytes, and a
// second run changes nothing (idempotent).
func TestCanonicalLayout(t *testing.T) {
	dir := tree(t, map[string]string{"spec/meta/order.schema.json": orderMeta, "spec/csv/planted.json": plantedIn})
	code, out, _ := fmtRun(t, "-root", dir, "-check")
	if code != 1 || !strings.Contains(out, "spec/csv/planted.json") || strings.Contains(out, "spec/kinds.json") {
		t.Fatalf("-check: %d %q", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "spec/csv/planted.json")); string(b) != plantedIn { // #nosec G304 -- a file of this test's own temporary or testdata folder
		t.Fatal("-check wrote the file")
	}
	if code, out, errs := fmtRun(t, "-root", dir); code != 0 {
		t.Fatalf("rewrite: %d %q %q", code, out, errs)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "spec/csv/planted.json")) // #nosec G304 -- a file of this test's own temporary or testdata folder
	if string(got) != plantedWant {
		t.Fatalf("canonical layout:\n%s\nwant:\n%s", got, plantedWant)
	}
	if code, out, _ := fmtRun(t, "-root", dir, "-check"); code != 0 || out != "" {
		t.Fatalf("not idempotent: %d %q", code, out)
	}
}

// The real spec files are canonical.
func TestRepositoryCanonical(t *testing.T) {
	if code, out, errs := fmtRun(t, "-root", repoRoot, "-check"); code != 0 {
		t.Fatalf("specfmt -check on the repository: %d\n%s%s", code, out, errs)
	}
}

// T-FMT-2: a file that breaks the profile (duplicate member, lone surrogate, integer beyond
// 2^53 − 1, NaN, BOM, not NFC) is listed as one that cannot be laid out, and never rewritten.
func TestProfileRefusals(t *testing.T) {
	bad := map[string]string{
		"spec/csv/dup.json":       `{"$schema": "meta/kinds.schema.json", "a": 1, "a": 2}`,
		"spec/csv/surrogate.json": "{\"$schema\": \"meta/kinds.schema.json\", \"a\": \"\\ud800\"}",
		"spec/csv/big.json":       `{"$schema": "meta/kinds.schema.json", "a": 9007199254740992}`,
		"spec/csv/nan.json":       `{"$schema": "meta/kinds.schema.json", "a": NaN}`,
		"spec/csv/bom.json":       "\xef\xbb\xbf{\"$schema\": \"meta/kinds.schema.json\"}",
		"spec/csv/nfc.json":       "{\"$schema\": \"meta/kinds.schema.json\", \"a\": \"e\U00000301\"}",
	}
	files := map[string]string{}
	for k, v := range bad {
		files[k] = v
	}
	dir := tree(t, files)
	code, out, _ := fmtRun(t, "-root", dir)
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
	for p, in := range bad {
		if !strings.Contains(out, p+": ") {
			t.Errorf("%s not listed:\n%s", p, out)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, p)); string(b) != in { // #nosec G304 -- a file of this test's own temporary or testdata folder
			t.Errorf("%s was rewritten", p)
		}
	}
}

// A file without a meta-schema cannot be laid out; a link is refused and the file behind it is
// not written.
func TestNoMetaAndLinks(t *testing.T) {
	dir := tree(t, map[string]string{"spec/csv/none.json": `{"a": 1}`})
	outside := t.TempDir()
	target := filepath.Join(outside, "t.json")
	if err := os.WriteFile(target, []byte(`{"$schema": "meta/kinds.schema.json", "kinds": [], "format": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "spec", "csv", "link.json")); err != nil {
		t.Fatal(err)
	}
	code, out, _ := fmtRun(t, "-root", dir)
	if code != 1 || !strings.Contains(out, "spec/csv/none.json: no meta-schema") || !strings.Contains(out, "spec/csv/link.json: a symbolic link") {
		t.Fatalf("%d:\n%s", code, out)
	}
	if b, _ := os.ReadFile(target); !strings.Contains(string(b), `"kinds": [], "format": 1`) { // #nosec G304 -- a file of this test's own temporary or testdata folder
		t.Fatal("the file behind a link was rewritten")
	}
}

// A file name with a line end, a tab or a terminal sequence is listed on one line, escaped: it
// cannot add a forged line to the list or act on the terminal (brief F-07 7).
func TestListedNamesEscaped(t *testing.T) {
	dir := tree(t, map[string]string{})
	odd := "odd\nforged2\tspec:forged2.json\t\tforged by a file name \x1b[2K"
	if err := os.WriteFile(filepath.Join(dir, "spec", odd), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := fmtRun(t, "-root", dir, "-check")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if code != 1 || len(lines) != 1 || !strings.HasPrefix(lines[0], `spec/odd\nforged2\tspec:forged2.json`) {
		t.Fatalf("exit %d, lines %q", code, lines)
	}
	for _, r := range lines[0] {
		if !unicode.IsGraphic(r) {
			t.Fatalf("control character %U printed in %q", r, lines[0])
		}
	}
}
