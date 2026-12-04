//go:build !router

package builtin

import (
	"strings"
	"testing"

	"nmb/internal/addons/format"
)

func TestThemesPassEveryCheck(t *testing.T) {
	th, err := Themes()
	if err != nil || len(th) != 2 {
		t.Fatalf("%v %d", err, len(th))
	}
	want := map[string]string{"classic-router": "side", "gaming-router": "top"}
	for _, x := range th {
		if !x.Package || x.CSS == "" || format.Word(format.Layouts(), x.Layout) != want[x.ID] || len(format.RuleFailures(&x.Colors)) != 0 {
			t.Errorf("%s: %+v", x.ID, x)
		}
		if r := format.CheckTheme(format.Canonical(&x)); r.Accepted() {
			t.Errorf("%s: a reserved id must not pass as an upload", x.ID)
		}
	}
}

// Style only: no maker's name in a built-in file (owner's rule for P-09t).
func TestNoVendorNames(t *testing.T) {
	for _, id := range format.BuiltInIDs() {
		b, _ := files.ReadFile(id + ".nmbtheme")
		low := strings.ToLower(string(b))
		for _, w := range []string{"tp-link", "tplink", "asus", "rog", "republic", "netgear", "linksys", "archer", "deco", "omada"} {
			if strings.Contains(low, w) {
				t.Errorf("%s holds %q", id, w)
			}
		}
	}
}
