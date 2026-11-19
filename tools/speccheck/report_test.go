package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

// forgedName is a file name that, printed as it is, would add a forged finding line and send a
// terminal sequence that erases a line; Git can carry such a name.
const forgedName = "odd\nforged2\tspec:forged2.json\t\tforged by a file name \x1b[2K"

// Each finding is one line of four fields, whatever a member name or a file name holds: a tab,
// a line end or a control character from the repository is printed as an escape (brief F-07 7).
func TestReportLinesCannotBeForged(t *testing.T) {
	dir := mkTree(t, map[string]string{
		"spec/csv/inj.json": `{"$schema": "meta/kinds.schema.json", "x\nforged_code\tspec~1forged.json\t\tthis line is forged\u001b[31mRED": 1}`,
	})
	if err := os.WriteFile(filepath.Join(dir, "spec", "csv", forgedName), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := len(check(t, dir, "schema", "kinds"))
	var out, errb bytes.Buffer
	if rc := runMain([]string{"-root", dir, "-only", "schema,kinds"}, &out, &errb); rc != 1 {
		t.Fatalf("exit %d, want 1:\n%s%s", rc, out.String(), errb.String())
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != want || want < 2 {
		t.Fatalf("%d lines for %d findings:\n%s", len(lines), want, out.String())
	}
	for _, l := range lines {
		if strings.Count(l, "\t") != 3 || strings.HasPrefix(l, "forged") {
			t.Errorf("line %q is not one finding of four fields", l)
		}
		for _, r := range l {
			if r != '\t' && !unicode.IsGraphic(r) {
				t.Errorf("control character %U printed in %q", r, l)
			}
		}
	}
	for _, esc := range []string{`odd\nforged2\tspec:forged2.json`, `/x\nforged_code\tspec~01forged.json\t\tthis line is forged\u001b[31mRED`} {
		if !strings.Contains(out.String(), esc) {
			t.Errorf("%s is not printed escaped:\n%s", esc, out.String())
		}
	}
}
