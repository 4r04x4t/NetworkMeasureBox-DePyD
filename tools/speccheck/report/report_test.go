package report

import (
	"strings"
	"testing"
	"unicode"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// Untrusted text never splits a line or a field and never reaches a terminal as a control
// character; plain text is kept as it is, and different texts stay different.
func TestFieldEscapes(t *testing.T) {
	for in, want := range map[string]string{
		"spec/csv/a.json":                   "spec/csv/a.json",
		"/kinds/0/folders/1":                "/kinds/0/folders/1",
		"Größe é ő 日本":                      "Größe é ő 日本",
		"a\nb":                              `a\nb`,
		"a\tb":                              `a\tb`,
		"a\rb":                              `a\rb`,
		"a\\nb":                             `a\\nb`,
		"\x1b[31mred":                       `\u001b[31mred`,
		"\u009b2K":                          `\u009b2K`,
		"\x7f":                              `\u007f`,
		"x\u2028y\u2029z":                   `x\u2028y\u2029z`,
		"\u202eevil":                        `\u202eevil`,
		"\xff\xfe":                          `\xff\xfe`,
		"\U000e0001":                        `\U000e0001`,
		"x\nforged_code\tspec~1forged.json": `x\nforged_code\tspec~1forged.json`,
	} {
		if got := Field(in); got != want {
			t.Errorf("Field(%q) = %q, want %q", in, got, want)
		}
	}
	if Field("a\\nb") == Field("a\nb") {
		t.Fatal("two texts give one field")
	}
}

// A line has exactly one tab between fields and one line feed at its end, whatever the fields
// hold.
func TestLineHasItsFields(t *testing.T) {
	l := Line("code", "odd\nforged2\tspec:forged2.json\t\tforged \x1b[2K", "/x\n", "msg\u0085next")
	if strings.Count(l, "\t") != 3 || strings.Count(l, "\n") != 1 || !strings.HasSuffix(l, "\n") {
		t.Fatalf("line %q", l)
	}
	for _, r := range strings.TrimSuffix(l, "\n") {
		if r != '\t' && !unicode.IsGraphic(r) {
			t.Fatalf("control character %U in %q", r, l)
		}
	}
}

// FuzzField: every output is one line of graphic text without tabs, and Field never panics.
func FuzzField(f *testing.F) {
	for _, s := range []string{"", "a/b", "x\n\t\x1b[2K\\", "\xff", "\u2028\u202e"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, r := range Field(s) {
			if !printable(r) || r == '\t' {
				t.Fatalf("Field(%q) holds %U", s, r)
			}
		}
	})
}
