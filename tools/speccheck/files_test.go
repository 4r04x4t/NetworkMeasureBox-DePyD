package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/spectree"
)

// The repository's own spec/ passes every check but modules. modules is left out by name, as
// tools/spec.sh leaves it out until spec/modules.json and the decision on the proving packages
// exist (docs/briefs/F-07a-notes.md, section 5 and request 4): on what main holds, internal/clock
// and the root package platform/ have no module, so modules gives modules_missing
// (TestModulesMissing proves the finding).
func TestRealTreePasses(t *testing.T) {
	checks, err := selectChecks("", "modules")
	if err != nil {
		t.Fatal(err)
	}
	if fs := check(t, repoRoot, checks...); len(fs) != 0 {
		t.Errorf("real tree:\n%s", dump(fs))
	}
}

// T-CHK-3: a file without a meta-schema, a top-level list or bare map, and a file whose first
// member is not $schema are refused (top_level_object, O-F04-774; F-04.md 1.5).
func TestFileForms(t *testing.T) {
	dir := mkTree(t, map[string]string{
		"spec/api/routes.json":          `{"format": 1, "routes": []}`,
		"spec/api/errors.json":          `[{"code": "x"}]`,
		"spec/api/roles.json":           `{"format": 1, "$schema": "meta/api-roles.schema.json"}`,
		"spec/api/stream.json":          `{"$schema": "meta/api-stream.schema.json", "format": 1}`,
		"spec/api/collector.json":       `{"$schema": "../meta/x.schema.json"}`,
		"spec/api/schemas/a/b.in.json":  `{"$schema": "meta/schema.schema.json", "type": "string"}`,
		"spec/api/schemas/a/c.out.json": "{\"$schema\": \"meta/schema.schema.json\",\r\n \"type\": \"string\"}",
		"spec/meta/bad.schema.json":     `{"$schema": "meta/schema.schema.json", "type": "string", "pattern": "^a"}`,
	})
	fs := check(t, dir)
	for _, c := range []struct{ code, file string }{
		{spectree.CodeNoMeta, "spec/api/routes.json"},
		{spectree.CodeTopLevel, "spec/api/routes.json"},
		{spectree.CodeTopLevel, "spec/api/errors.json"},
		{spectree.CodeNoMeta, "spec/api/errors.json"},
		{spectree.CodeTopLevel, "spec/api/roles.json"},
		{spectree.CodeNoMeta, "spec/api/roles.json"},  // meta-schema not written
		{spectree.CodeNoMeta, "spec/api/stream.json"}, // the same
		{spectree.CodeNoMeta, "spec/api/collector.json"},
		{schema.CodeKeyword, "spec/meta/bad.schema.json"},
		{schema.CodeUnknownMember, "spec/meta/bad.schema.json"},
	} {
		if !has(fs, c.code, c.file) {
			t.Errorf("no %s on %s:\n%s", c.code, c.file, dump(fs))
		}
	}
	for _, ok := range []string{"spec/api/schemas/a/b.in.json", "spec/api/schemas/a/c.out.json"} {
		for _, f := range fs {
			if f.File == ok {
				t.Errorf("valid schema file refused: %s %s", f.Code, f.Msg)
			}
		}
	}
}

// A limit of spec/meta/limits.json fits a 32-bit int: specgen writes it as a Go constant that
// the tools use as an int, which has 32 bits on arm v7, mips and mipsle (review round 1: 3e9
// passed and the arm build failed).
func TestLimitsFitInt32(t *testing.T) {
	limits := `{"$schema": "meta/meta-limits.schema.json", "format": 1, "limits": [
	 {"desc": "d", "name": "spec_file_max", "unit": "bytes", "value": %d}]}`
	for v, want := range map[int64]bool{2147483647: true, 2147483648: false, 3000000000: false} {
		fs := check(t, mkTree(t, map[string]string{"spec/meta/limits.json": fmt.Sprintf(limits, v)}), "schema")
		if ok := !has(fs, schema.CodeMaximum, "spec/meta/limits.json", "/limits/0/value"); ok != want {
			t.Errorf("limit %d: accepted %v, want %v:\n%s", v, ok, want, dump(fs))
		}
	}
}

// Links under a spec root are refused and never followed.
func TestLinksRefused(t *testing.T) {
	dir := mkTree(t, nil)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "x.json"), []byte(`{"$schema": "meta/kinds.schema.json"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "spec", "codes")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "x.json"), filepath.Join(dir, "spec", "fuzz.json")); err != nil {
		t.Fatal(err)
	}
	fs := check(t, dir)
	if !has(fs, spectree.CodeLink, "spec/codes") || !has(fs, spectree.CodeLink, "spec/fuzz.json") {
		t.Fatalf("links not refused:\n%s", dump(fs))
	}
	for _, f := range fs {
		if f.File == "spec/codes/x.json" {
			t.Fatalf("a file behind a link was read: %+v", f)
		}
	}
}

// T-CHK-4 (KF-0116): a code list outside spec/codes/ and a schema enum that copies a code list's
// values are refused; naming the list by x-ref-kind passes.
func TestNoLocalCopies(t *testing.T) {
	dir := mkTree(t, map[string]string{
		"spec/meta/codes.schema.json":  codesMeta,
		"spec/codes/box_mode.json":     boxModes,
		"spec/config/box_modes.json":   boxModes,
		"spec/api/schemas/a/b.in.json": `{"$schema": "meta/schema.schema.json", "type": "string", "enum": ["mode_a", "mode_b", "standalone", "auto"]}`,
		"spec/api/schemas/a/c.in.json": `{"$schema": "meta/schema.schema.json", "type": "string", "x-ref-kind": "code:box_mode"}`,
		"spec/api/schemas/a/d.in.json": `{"$schema": "meta/schema.schema.json", "type": "string", "enum": ["mode_a", "auto"]}`,
	})
	fs := check(t, dir, "nolocalcopies")
	if !has(fs, codeNoLocalCopy, "spec/config/box_modes.json") || !has(fs, codeNoLocalCopy, "spec/api/schemas/a/b.in.json", "/enum") {
		t.Fatalf("local copies not refused:\n%s", dump(fs))
	}
	if len(fs) != 2 {
		t.Fatalf("want exactly the two copies:\n%s", dump(fs))
	}
}

// surfaceMeta describes a surface table four ways: records and a map that write the codes again,
// and records and a map that refer to the code list.
const surfaceMeta = `{"$schema": "meta/schema.schema.json", "type": "object", "additionalProperties": false, "properties": {
 "$schema": {"type": "string"},
 "modes": {"type": "array", "items": {"type": "object", "additionalProperties": false,
  "properties": {"code": {"type": "string"}, "label": {"type": "string"}}}},
 "ref_modes": {"type": "array", "items": {"type": "object", "additionalProperties": false,
  "properties": {"code": {"type": "string", "x-ref-kind": "code:box_mode"}, "label": {"type": "string"}}}},
 "names": {"type": "array", "items": {"type": "string"}},
 "labels": {"type": "object", "additionalProperties": {"type": "string"}, "x-keys": "member_name", "x-maxMembers": 9},
 "ref_labels": {"type": "object", "additionalProperties": {"type": "string"}, "x-keys": "code:box_mode", "x-maxMembers": 9}}}`

// T-CHK-4, data tables (brief F-07 2.3, review round 1): a surface table written as data that
// holds every value of a code list is refused, as records, as a list and as the keys of a map;
// the same table whose schema refers to the list (x-ref-kind, x-keys code:<list>) passes.
func TestNoLocalCopiesInData(t *testing.T) {
	rows := `[{"code": "mode_a", "label": "A"}, {"code": "mode_b", "label": "B"}, {"code": "standalone", "label": "S"}]`
	labels := `{"mode_a": "A", "mode_b": "B", "standalone": "S"}`
	dir := mkTree(t, map[string]string{
		"spec/meta/codes.schema.json": codesMeta, "spec/codes/box_mode.json": boxModes,
		"spec/meta/csv-columns.schema.json": surfaceMeta,
		"spec/csv/copy.json": `{"$schema": "meta/csv-columns.schema.json", "modes": ` + rows + `, "labels": ` + labels +
			`, "names": ["standalone", "mode_b", "mode_a", "mode_a"]}`,
		"spec/csv/refer.json": `{"$schema": "meta/csv-columns.schema.json", "ref_modes": ` + rows + `, "ref_labels": ` + labels + `}`,
	})
	fs := check(t, dir, "nolocalcopies")
	for _, ptr := range []string{"/modes", "/labels", "/names"} {
		if !has(fs, codeNoLocalCopy, "spec/csv/copy.json", ptr) {
			t.Errorf("no finding at %s", ptr)
		}
	}
	if len(fs) != 3 {
		t.Errorf("want the three copies only")
	}
	if t.Failed() {
		t.Log(dump(fs))
	}
}

// T-CHK-5: every cross-reference kind of F-04.md 1.5, unresolved once, fails naming the file and
// the member: a code value (code:<list>), an event parameter's code list (code_list), a key's
// writers channel (a value of the channel code list, code:<list>; the list's name is C-01's to
// give, planted here as channel), a route, a route error code (api_error), a file's owner
// package (package, from the register by package), a module, a kind, a meta-schema and a
// compare kind; an unknown registry and a missing list fail too. (Cited ids: TestCitedIDs; the
// translation key families of F-04f 4.12.2 coverage are C-06's check, notes section 5.)
func TestCrossReferences(t *testing.T) {
	refs := `{"$schema": "meta/schema.schema.json", "type": "object", "additionalProperties": false, "properties": {
	 "c": {"type": "string", "x-ref-kind": "code:box_mode"}, "m": {"type": "string", "x-ref-kind": "module"},
	 "r": {"type": "string", "x-ref-kind": "route"}, "e": {"type": "string", "x-ref-kind": "api_error"},
	 "k": {"type": "string", "x-ref-kind": "kind"}, "s": {"type": "string", "x-ref-kind": "meta"},
	 "v": {"type": "string", "x-ref-kind": "compare"}, "u": {"type": "string", "x-ref-kind": "no_such_registry"},
	 "n": {"type": "string", "x-ref-kind": "code:missing_list"}, "l": {"type": "string", "x-ref-kind": "code_list"},
	 "w": {"type": "array", "items": {"type": "string", "x-ref-kind": "code:channel"}},
	 "o": {"type": "string", "x-ref-kind": "package"}}}`
	good := `{"$schema": "meta/refs.schema.json", "c": "standalone", "e": "not_found", "k": "codes", "m": "probe",
	 "r": "status", "s": "kinds", "v": "json", "l": "box_mode", "w": ["api", "cli"], "o": "F-04e"}`
	bad := `{"$schema": "meta/refs.schema.json", "c": "auto", "e": "nope", "k": "nope", "m": "nope", "n": "x",
	 "r": "nope", "s": "nope", "u": "x", "v": "nope", "l": "box_modes", "w": ["api", "collectorx"], "o": "Q-99"}`
	tree := map[string]string{
		"spec/meta/codes.schema.json": codesMeta, "spec/codes/box_mode.json": boxModes, "spec/meta/refs.schema.json": refs,
		"spec/codes/channel.json": `{"$schema": "meta/codes.schema.json", "format": 1, "values": [{"display": false, "value": "api"},
		 {"display": false, "value": "cli"}]}`,
		"docs/requirements/BY_PACKAGE.md": "# Register\n\n### F-04 Contracts\n\n### C-01 Configuration\n",
		"spec/modules.json":               `{"$schema": "meta/modules.schema.json", "format": 1, "modules": [{"desc": "d", "kind": "component", "module": "probe", "owner": "M-01"}]}`,
		"spec/api/routes.json":            `{"$schema": "meta/refs.schema.json", "r": "status", "routes": [{"id": "status"}]}`,
		"spec/api/errors.json":            `{"$schema": "meta/refs.schema.json", "codes": [{"code": "not_found"}]}`,
		"spec/vectors/compare.json":       `{"$schema": "meta/refs.schema.json", "kinds": [{"kind": "json"}]}`,
	}
	tree["spec/csv/good.json"] = good
	tree["spec/csv/bad.json"] = bad
	fs := check(t, mkTree(t, tree), "refs")
	for _, ptr := range []string{"/c", "/e", "/k", "/l", "/m", "/n", "/o", "/r", "/s", "/u", "/v", "/w/1"} {
		if !has(fs, schema.CodeRefUnresolved, "spec/csv/bad.json", ptr) {
			t.Errorf("no unresolved reference at %s", ptr)
		}
	}
	for _, f := range fs {
		if f.File == "spec/csv/good.json" || f.Pointer == "/w/0" {
			t.Errorf("resolved reference refused: %s %s %s", f.File, f.Pointer, f.Msg)
		}
	}
	if t.Failed() {
		t.Log(dump(fs))
	}
}
