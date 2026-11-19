package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/tier"
	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/speclimits"
	"nmb/tools/speccheck/spectree"
)

// Bounds of the hostile-input tests of review round 2. Time is compared with the same work on a
// harmless input of the same size in the same process (a short name, one folder entry), so the
// bound holds on the PC and under QEMU alike: the faults took 20 to 100 times the harmless run,
// the fixed code about once. hostileCeiling only stops a run that would never end. The
// allocation bound is the deterministic one: building every pointer in full allocated values x
// name length (gigabytes for one 1 MiB file).
const (
	hostileRatio   = 4
	hostileSlack   = 2 * time.Second
	hostileCeiling = 4 * time.Minute
	hostileAlloc   = 512 << 20 // bytes allocated by one run over one hostile file
	hostileOut     = 1 << 20   // bytes of findings text one run keeps
)

// longMeta is a map-form meta-schema whose values are lists of free strings (the shape of the
// verifier's mklong.py).
const longMeta = `{"$schema": "meta/schema.schema.json", "type": "object", "additionalProperties": false, "properties": {
 "$schema": {"type": "string"},
 "m": {"type": "object", "x-keys": "member_name", "x-maxMembers": 9, "additionalProperties": {"type": "array", "items": {"type": "string"}}}}}`

// longFile fills one spec file up to spec_file_max with copies of item under one member name of
// nameLen bytes.
func longFile(meta string, nameLen int, item string) string {
	head := `{"$schema":"meta/` + meta + `.schema.json","m":{"` + strings.Repeat("A", nameLen) + `":[`
	tail := `]}}`
	n := (speclimits.SpecFileMax - len(head) - len(tail)) / (len(item) + 1)
	return head + strings.Repeat(item+",", n-1) + item + tail
}

// measured runs work (failing the test at limit) and returns its time and the bytes it allocated.
func measured(t *testing.T, what string, limit time.Duration, work func()) (time.Duration, uint64) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	done := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		work()
	}()
	hung := tier.RealDeadline(t, limit)
	select {
	case <-done:
	case <-hung.Done():
		t.Fatalf("%s did not end in %v: work that grows with the hostile part", what, limit)
	}
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	alloc := after.TotalAlloc - before.TotalAlloc
	t.Logf("%s: %v, %d MB allocated", what, took.Round(time.Millisecond), alloc>>20)
	return took, alloc
}

// limitOf is the time a hostile run may take: hostileRatio times the harmless run, plus slack.
func limitOf(t *testing.T, base time.Duration) time.Duration {
	t.Helper()
	limit := hostileRatio*base + hostileSlack
	t.Logf("limit %v (%d x the harmless run %v + %v)", limit.Round(time.Millisecond), hostileRatio, base.Round(time.Millisecond), hostileSlack)
	return limit
}

// longTree writes a tree with one long-name file.
func longTree(t *testing.T, meta string, nameLen int, item string) string {
	t.Helper()
	return mkTree(t, map[string]string{
		"spec/meta/csv-columns.schema.json": longMeta,
		"spec/csv/long.json":                longFile(meta, nameLen, item),
	})
}

func findingsText(fs []schema.Finding) int {
	n := 0
	for _, f := range fs {
		n += len(f.Pointer) + len(f.Msg) + len(f.File)
	}
	return n
}

// N1: a long member name above many values costs neither time nor memory per value times the
// name, and the findings kept are bounded (each clipped, a count of the rest).
func TestLongNameBounded(t *testing.T) {
	tier.Need(t, tier.Unit)
	// These tests measure work on one goroutine; under the race detector they take minutes and its
	// allocation counts do not measure the code, so they run in the gate's runs B to F.
	if raceBuild {
		t.Skip("work bounds are measured without the race detector (gate runs B to F)")
	}
	t.Run("meta-schema enums under a 64 KB name", testLongNameEnums)
	cases := []struct {
		name    string
		meta    string
		nameLen int
		item    string
		want    string // a code that must be found (and counted past its bound), "" for none
	}{
		{"32 KB name, empty strings, kinds meta", "kinds", 32000, `""`, ""},
		{"32 KB name, empty strings", "csv-columns", 32000, `""`, ""},
		{"64 KB name, empty strings", "csv-columns", 64000, `""`, ""},
		{"4 KB name, unknown KF ids", "csv-columns", 4000, `"KF-9999"`, codeIDUnknown},
		{"8 KB name, unknown KF ids", "csv-columns", 8000, `"KF-9999"`, codeIDUnknown},
	}
	base := map[string]time.Duration{}
	for _, item := range []string{`""`, `"KF-9999"`} {
		dir := longTree(t, "csv-columns", 8, item)
		base[item], _ = measured(t, "harmless run: 8-byte name, items "+item, hostileCeiling, func() { _ = check(t, dir) })
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := longTree(t, c.meta, c.nameLen, c.item)
			var fs []schema.Finding
			_, alloc := measured(t, c.name, limitOf(t, base[c.item]), func() { fs = check(t, dir) })
			if alloc > hostileAlloc {
				t.Errorf("%d MB allocated, the bound is %d MB", alloc>>20, hostileAlloc>>20)
			}
			if n := findingsText(fs); n > hostileOut {
				t.Errorf("%d bytes of findings, the bound is %d", n, hostileOut)
			}
			if c.want == "" {
				return
			}
			kept, counted := keptAndCounted(fs, c.want, "spec/csv/long.json")
			if kept != schema.MaxPerFileCode+1 || counted == 0 {
				t.Errorf("%s: %d kept, %d counted; want %d kept and a count of the rest", c.want, kept, counted, schema.MaxPerFileCode+1)
			}
		})
	}
}

// keptAndCounted returns the findings of code in file that are kept and the number counted.
func keptAndCounted(fs []schema.Finding, code, file string) (kept, counted int) {
	for _, f := range fs {
		if f.Code == code && f.File == file {
			kept++
			counted += f.More
		}
	}
	return kept, counted
}

// hostileKinds is a kinds registry with extra kinds of many folders each, beside the real ones:
// every folder entry is spec/h with its own name patterns, so a lookup that compares every file
// with every entry and every pattern costs files x folders x names.
func hostileKinds(t *testing.T, kinds, folders, names int) string {
	t.Helper()
	real := realSpec(t)[spectree.KindsPath]
	var ks []string
	for k := range kinds {
		var fs []string
		for f := range folders {
			var ns []string
			for n := range names {
				ns = append(ns, fmt.Sprintf(`"*.%d-%d-%d"`, k, f, n))
			}
			fs = append(fs, fmt.Sprintf(`{"metas": [], "names": [%s], "owner": "F-07a", "path": "spec/h", "raw": true, "sub": true}`,
				strings.Join(ns, ",")))
		}
		ks = append(ks, fmt.Sprintf(`{"folders": [%s], "kind": "h%d"}`, strings.Join(fs, ","), k))
	}
	i := strings.Index(real, `"kinds": [`) + len(`"kinds": [`)
	return real[:i] + strings.Join(ks, ",") + "," + real[i:]
}

// manyFiles writes n one-byte files into a folder of the tree.
func manyFiles(t *testing.T, dir, folder string, n int) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(folder))
	if err := os.MkdirAll(full, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		if err := os.WriteFile(filepath.Join(full, fmt.Sprintf("f%d.0-0-0", i)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// N2: a kinds registry over its bounds is refused before it is used; one within its bounds is
// looked up through an index, not files x folders x names.
func TestKindsBoundsFirst(t *testing.T) {
	tier.Need(t, tier.Unit)
	// These tests measure work on one goroutine; under the race detector they take minutes and its
	// allocation counts do not measure the code, so they run in the gate's runs B to F.
	if raceBuild {
		t.Skip("work bounds are measured without the race detector (gate runs B to F)")
	}
	t.Run("over the bounds", func(t *testing.T) {
		dir := mkTree(t, map[string]string{spectree.KindsPath: hostileKinds(t, 1, 2300, 20)})
		manyFiles(t, dir, "spec/h/a", 20000)
		var fs []schema.Finding
		measured(t, "2,300 folders of 20 names, 20,000 files", hostileCeiling, func() { fs = check(t, dir, "kinds") })
		if !has(fs, spectree.CodeKindsBounds, spectree.KindsPath) {
			t.Errorf("no %s:\n%s", spectree.CodeKindsBounds, dump(fs))
		}
		if len(fs) != 1 {
			t.Errorf("%d findings; a refused registry gives one", len(fs))
		}
	})
	t.Run("at the bounds", func(t *testing.T) {
		harmless := mkTree(t, map[string]string{spectree.KindsPath: hostileKinds(t, 1, 1, 1)})
		manyFiles(t, harmless, "spec/h/a", 20000)
		base, _ := measured(t, "harmless run: one entry of one name, 20,000 files", hostileCeiling, func() { _ = check(t, harmless, "kinds") })
		dir := mkTree(t, map[string]string{spectree.KindsPath: hostileKinds(t, 40, 64, 20)})
		manyFiles(t, dir, "spec/h/a", 20000)
		var fs []schema.Finding
		what := "40 kinds x 64 folders x 20 names, 20,000 files"
		measured(t, what, limitOf(t, base), func() { fs = check(t, dir, "kinds") })
		if has(fs, spectree.CodeKindsBounds, spectree.KindsPath) || has(fs, codeKindsUncovered, "spec/h/a/f0.0-0-0") {
			t.Errorf("a registry within its bounds refused, or a covered file not found:\n%s", dump(fs[:min(len(fs), 20)]))
		}
		// Review round 3: 64 entries of 64 metas each on one path; a lookup that copies the
		// metas it may allow costs files x 4,096.
		dir = mkTree(t, map[string]string{spectree.KindsPath: metasKinds(t)})
		manyFiles(t, dir, "spec/h/a", 20000)
		what = "64 folders x 64 metas on spec/h, 20,000 files"
		_, alloc := measured(t, what, limitOf(t, base), func() { fs = check(t, dir, "kinds") })
		if alloc > hostileAlloc {
			t.Errorf("%s: %d MB allocated, the bound is %d MB", what, alloc>>20, hostileAlloc>>20)
		}
		if has(fs, spectree.CodeKindsBounds, spectree.KindsPath) || has(fs, codeKindsUncovered, "spec/h/a/f0.0-0-0") {
			t.Errorf("a registry within its bounds refused, or a covered file not found:\n%s", dump(fs[:min(len(fs), 20)]))
		}
	})
}

// metasKinds is the real registry and one more kind: 64 folder entries of spec/h (sub, names
// "*"), each allowing 64 meta-schemas of its own (4,096 in all, the verifier's round 3 shape).
func metasKinds(t *testing.T) string {
	t.Helper()
	real := realSpec(t)[spectree.KindsPath]
	var fs []string
	for f := range 64 {
		var ms []string
		for m := range 64 {
			ms = append(ms, fmt.Sprintf(`"m%d-%d"`, f, m))
		}
		fs = append(fs, fmt.Sprintf(`{"metas": [%s], "names": ["*"], "owner": "F-07a", "path": "spec/h", "raw": false, "sub": true}`, strings.Join(ms, ",")))
	}
	i := strings.Index(real, `"kinds": [`) + len(`"kinds": [`)
	return real[:i] + `{"folders": [` + strings.Join(fs, ",") + `], "kind": "hm"},` + real[i:]
}

// The bounds in code are the maxItems and x-maxBytes of spec/meta/kinds.schema.json.
func TestKindsBoundsMatch(t *testing.T) {
	meta := realSpec(t)["spec/meta/kinds.schema.json"]
	for _, want := range []string{
		fmt.Sprintf(`"maxItems": %d`, spectree.MaxKinds), fmt.Sprintf(`"maxItems": %d`, spectree.MaxFolders),
		fmt.Sprintf(`"x-maxBytes": %d`, spectree.MaxPattern),
	} {
		if !strings.Contains(meta, want) {
			t.Errorf("spec/meta/kinds.schema.json has no %s", want)
		}
	}
	if spectree.MaxKinds != 64 || spectree.MaxFolders != 64 || spectree.MaxNames != 64 || spectree.MaxMetas != 64 {
		t.Error("the kinds bounds differ from the 64 of spec/meta/kinds.schema.json")
	}
}

// evasionMeta allows the three shapes a code list was hidden in (the verifier's TestZZEvasions).
const evasionMeta = `{"$schema": "meta/schema.schema.json", "type": "object", "additionalProperties": false, "properties": {
 "$schema": {"type": "string"},
 "byval": {"type": "object", "additionalProperties": {"type": "string"}, "x-keys": "member_name", "x-maxMembers": 9},
 "pairs": {"type": "array", "items": {"type": "array", "items": {"type": "string"}}},
 "nested": {"type": "array", "items": {"type": "object", "additionalProperties": false, "properties": {"m": {"type": "object", "additionalProperties": false, "properties": {"code": {"type": "string"}}}}}}}}`

// N3: a whole code list written as map values, as pairs or one level deeper in records is a
// local copy as much as a list of records.
func TestNoLocalCopyShapes(t *testing.T) {
	dir := mkTree(t, map[string]string{
		"spec/meta/codes.schema.json": codesMeta, "spec/codes/box_mode.json": boxModes,
		"spec/meta/csv-columns.schema.json": evasionMeta,
		"spec/csv/a.json":                   `{"$schema": "meta/csv-columns.schema.json", "byval": {"a": "mode_a", "b": "mode_b", "s": "standalone"}}`,
		"spec/csv/b.json":                   `{"$schema": "meta/csv-columns.schema.json", "pairs": [["mode_a", "A"], ["mode_b", "B"], ["standalone", "S"]]}`,
		"spec/csv/c.json":                   `{"$schema": "meta/csv-columns.schema.json", "nested": [{"m": {"code": "mode_a"}}, {"m": {"code": "mode_b"}}, {"m": {"code": "standalone"}}]}`,
		"spec/csv/d.json":                   `{"$schema": "meta/csv-columns.schema.json", "pairs": [["mode_a", "A"], ["mode_b", "B"]]}`,
	})
	fs := check(t, dir, "nolocalcopies")
	for _, want := range [][2]string{{"spec/csv/a.json", "/byval"}, {"spec/csv/b.json", "/pairs"}, {"spec/csv/c.json", "/nested"}} {
		if !has(fs, codeNoLocalCopy, want[0], want[1]) {
			t.Errorf("no %s at %s %s:\n%s", codeNoLocalCopy, want[0], want[1], dump(fs))
		}
	}
	if has(fs, codeNoLocalCopy, "spec/csv/d.json") {
		t.Errorf("a part of a code list refused:\n%s", dump(fs))
	}
}

// enumSchema fills one schema file up to spec_file_max with enums that each copy the code list
// box_mode, under one $defs entry of nameLen bytes (the verifier's round 3 shape).
func enumSchema(nameLen int) string {
	head := `{"$schema":"meta/schema.schema.json","$defs":{"` + strings.Repeat("A", nameLen) + `":{"anyOf":[`
	tail := `]}}}`
	item := `{"enum":["mode_a","mode_b","standalone"]}`
	n := (speclimits.SpecFileMax - len(head) - len(tail)) / (len(item) + 1)
	return head + strings.Repeat(item+",", n-1) + item + tail
}

// Review round 3, N1: every enum of a schema that copies a code list was a finding with its full
// pointer, kept without a bound.
func testLongNameEnums(t *testing.T) {
	tree := func(nameLen int) string {
		return mkTree(t, map[string]string{
			"spec/meta/codes.schema.json": codesMeta, "spec/codes/box_mode.json": boxModes,
			"spec/meta/zz.schema.json": enumSchema(nameLen),
		})
	}
	harmless := tree(8)
	base, _ := measured(t, "harmless run: 8-byte name, enums", hostileCeiling, func() { _ = check(t, harmless, "nolocalcopies") })
	dir := tree(64000)
	var fs []schema.Finding
	_, alloc := measured(t, "64 KB name, enums", limitOf(t, base), func() { fs = check(t, dir, "nolocalcopies") })
	if alloc > hostileAlloc {
		t.Errorf("%d MB allocated, the bound is %d MB", alloc>>20, hostileAlloc>>20)
	}
	if n := findingsText(fs); n > hostileOut {
		t.Errorf("%d bytes of findings, the bound is %d", n, hostileOut)
	}
	if kept, counted := keptAndCounted(fs, codeNoLocalCopy, "spec/meta/zz.schema.json"); kept != schema.MaxPerFileCode+1 || counted == 0 {
		t.Errorf("%d kept, %d counted; want %d kept and a count of the rest", kept, counted, schema.MaxPerFileCode+1)
	}
}
