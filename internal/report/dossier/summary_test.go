package dossier

import (
	"strings"
	"testing"
)

// The mail's summary is in every language, names the box and the verdict, and carries no line
// break in its subject.
func TestSummary(t *testing.T) {
	c, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range Langs {
		subj, text, err := Summary(c, l, fixture())
		if err != nil {
			t.Fatal(l, err)
		}
		if strings.ContainsAny(subj, "\r\n") || !strings.Contains(subj, "box-1") || !strings.Contains(text, "box-1") ||
			strings.Contains(text, "report.") {
			t.Errorf("%s: %q\n%s", l, subj, text)
		}
	}
	d := fixture()
	d.End = d.Start
	if _, _, err := Summary(c, "en", d); err != ErrWindow {
		t.Fatal(err)
	}
	if _, _, err := Summary(c, "xx", fixture()); err != ErrLang {
		t.Fatal(err)
	}
}
