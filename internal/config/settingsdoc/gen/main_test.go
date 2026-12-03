package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCatalogCurrent: the committed catalog_gen.go is what the generator makes of keys.json and
// the UI's texts now, and every check passes (every active key described in all 11 languages).
func TestCatalogCurrent(t *testing.T) {
	src, findings, err := Generate("../../../../spec/config/keys.json", "../../../../web/general/i18n")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range findings {
		t.Error(f)
	}
	have, err := os.ReadFile("../catalog_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(have, src) {
		t.Fatal("catalog_gen.go is stale: run go generate ./internal/config/settingsdoc")
	}
}

// writeBed is a key table of two keys and the texts of the 11 languages; drop removes one text.
func writeBed(t *testing.T, drop, extra string) (string, string) {
	dir := t.TempDir()
	spec := filepath.Join(dir, "keys.json")
	keys := `{"keys":{"a.x":{"status":"active","doc":"config.a.x"},"a.old":{"status":"removed","doc":"config.a.old"}}}`
	if err := os.WriteFile(spec, []byte(keys), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, lang := range languages {
		texts := map[string]string{"config.a.label": "A", "config.a.x.label": "X", "config.a.x.help": "Does x."}
		if lang == "hu" {
			delete(texts, drop)
			if extra != "" {
				texts[extra] = "left over"
			}
		}
		var b strings.Builder
		b.WriteString("{")
		first := true
		for k, v := range texts {
			if !first {
				b.WriteString(",")
			}
			first = false
			b.WriteString(`"` + k + `":"` + v + `"`)
		}
		b.WriteString("}")
		if err := os.WriteFile(filepath.Join(dir, lang+".json"), []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return spec, dir
}

// TestMissingTranslationFound: a text missing in one language, or one left of a key that is
// gone, is a finding (and run exits 1).
func TestMissingTranslationFound(t *testing.T) {
	spec, dir := writeBed(t, "", "")
	if _, f, err := Generate(spec, dir); err != nil || len(f) != 0 {
		t.Fatalf("clean bed: %v %v", f, err)
	}
	for _, c := range []struct{ drop, extra, want string }{
		{"config.a.x.help", "", "hu: missing config.a.x.help"},
		{"config.a.label", "", "hu: missing config.a.label"},
		{"", "config.a.old.label", "hu: config.a.old.label belongs to no active key"},
	} {
		spec, dir := writeBed(t, c.drop, c.extra)
		_, f, err := Generate(spec, dir)
		if err != nil || len(f) != 1 || !strings.HasPrefix(f[0], c.want) {
			t.Errorf("%+v: findings %v %v", c, f, err)
		}
		var out, errOut bytes.Buffer
		if code := run([]string{"-spec", spec, "-i18n", dir, "-out", filepath.Join(t.TempDir(), "x.go")}, &out, &errOut); code != 1 {
			t.Errorf("%+v: exit %d", c, code)
		}
	}
}

// TestCheckStale: -check exits 1 on a stale file and 0 on a current one.
func TestCheckStale(t *testing.T) {
	spec, dir := writeBed(t, "", "")
	out := filepath.Join(t.TempDir(), "c.go")
	var o, e bytes.Buffer
	if code := run([]string{"-spec", spec, "-i18n", dir, "-out", out}, &o, &e); code != 0 {
		t.Fatalf("write: %d %s", code, e.String())
	}
	if code := run([]string{"-spec", spec, "-i18n", dir, "-out", out, "-check"}, &o, &e); code != 0 {
		t.Fatalf("check current: %d %s", code, e.String())
	}
	if err := os.WriteFile(out, []byte("package settingsdoc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"-spec", spec, "-i18n", dir, "-out", out, "-check"}, &o, &e); code != 1 {
		t.Fatalf("check stale: %d", code)
	}
}
