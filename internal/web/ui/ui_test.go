package ui

import (
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// The embedded set loads; every file the manifest names is there and unpacks; a page address
// is an exact match; an asset has its hash in its name and as its ETag.
func TestEmbeddedSet(t *testing.T) {
	u, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(u.langs) != 11 || len(u.shells) != 11 || len(u.assets) < 6+4*11 {
		t.Fatalf("%d languages, %d shells, %d assets", len(u.langs), len(u.shells), len(u.assets))
	}
	for path, e := range u.assets {
		a, ok := u.Asset(path)
		if !ok || a.Type == "" || !strings.Contains(path, strings.Trim(a.ETag, `"`)) || len(unpack(t, a.Gzip)) == 0 {
			t.Errorf("%s: %+v (%s)", path, e, a.ETag)
		}
	}
	for _, l := range u.langs {
		doc := unpack(t, u.Shell(l.ID).Gzip)
		if !strings.Contains(doc, `<html lang="`+l.Tag+`"`) || strings.Contains(doc, "{{") {
			t.Errorf("shell %s is not that language's document", l.ID)
		}
	}
	if got := unpack(t, u.Shell("xx").Gzip); !strings.Contains(got, `<html lang="en"`) {
		t.Error("an unknown language did not get the English shell")
	}
}

// A page address is an exact match of the page table; nothing outside the tables is served.
func TestPagesAndUnknownAssets(t *testing.T) {
	u, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{"/": true, "/speed": true, "/outages": true, "": false, "/speed/": false, "/Speed": false,
		"/api/status": false, "/assets": false} {
		if u.Page(path) != want {
			t.Errorf("Page(%q) = %v", path, !want)
		}
	}
	if _, ok := u.Asset("/assets/manifest.json"); ok {
		t.Error("the manifest is served as an asset")
	}
	if _, ok := u.Asset("/assets/../manifest.json"); ok {
		t.Error("a path outside the table was found")
	}
}

func unpack(t *testing.T, b []byte) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// The language of a request is always an id of the built-in list.
func TestLang(t *testing.T) {
	u, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ param, accept, want string }{
		{"hu", "de", "hu"}, {"", "de", "de"}, {"", "", "en"}, {"../etc", "", "en"}, {"EN", "ro", "ro"}, {"", "PT-br", "pt_br"},
		{"", "pt-PT", "pt"}, {"", "zh-Hant-TW", "zh"}, {"", "ja, ko;q=0.9", "en"}, {"", "de;q=abc, fr", "fr"},
		{"", strings.Repeat("xx,", 40) + "hu", "en"}, {"", "*, uk;q=0.5", "uk"},
	} {
		if got := u.Lang(c.param, c.accept); got != c.want {
			t.Errorf("Lang(%q, %q) = %q, want %q", c.param, c.accept, got, c.want)
		}
	}
}
