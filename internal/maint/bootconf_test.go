//go:build !router

package maint

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fakeBoot is the machine of the import: files by path, the renames and the handed-over text.
type fakeBoot struct {
	files   map[string][]byte
	renamed []string
	written []byte
	failRen bool
	order   []string
}

func (f *fakeBoot) ReadBootConf(p string, max int) ([]byte, error) {
	b, ok := f.files[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	if len(b) > max {
		return nil, errBootFile
	}
	return b, nil
}

func (f *fakeBoot) Rename(from, to string) error {
	f.order = append(f.order, "rename")
	if f.failRen {
		return errors.New("read-only")
	}
	f.renamed = append(f.renamed, from+">"+to)
	delete(f.files, from)
	return nil
}

func (f *fakeBoot) WriteImport(b []byte) error {
	f.order = append(f.order, "write")
	f.written = b
	return nil
}

// check accepts known plain keys; wifi.psk is a secret.
func check(name, v string) string {
	switch name {
	case "wifi.psk":
		return BootCodeSecret
	case "iperf.duration":
		if v == "x" {
			return BootCodeInvalid
		}
		return ""
	case "web.language":
		return ""
	}
	return BootCodeUnknown
}

func importer(f *fakeBoot) *BootImporter {
	return &BootImporter{Sys: f, Paths: []string{"/boot/firmware/nmb.conf", "/boot/nmb.conf"}, Check: check}
}

// MISC-B1: the file is renamed before anything is handed over; known keys pass, a secret and
// an unknown key are refused by name, never as a value; a second run finds nothing.
func TestBootImport(t *testing.T) {
	f := &fakeBoot{files: map[string][]byte{"/boot/nmb.conf": []byte(
		"# edited on a PC\r\n[iperf]\r\nduration = 20\r\n[wifi]\npsk = hunter2hunter2\n[web]\nlanguage = de\n[evil]\nkey = 1\n")}}
	b := importer(f)
	r := b.Run()
	if r == nil || r.Result != "imported" || !slices.Equal(r.Keys, []string{"iperf.duration", "web.language"}) ||
		!slices.Equal(r.Refused, []string{"wifi.psk:secret", "evil.key:unknown"}) {
		t.Fatalf("report %+v", r)
	}
	if string(f.written) != "iperf.duration = 20\nweb.language = de\n" || strings.Contains(string(f.written), "hunter2") {
		t.Fatalf("handed over %q", f.written)
	}
	if !slices.Equal(f.order, []string{"rename", "write"}) || f.renamed[0] != "/boot/nmb.conf>/boot/nmb.conf.imported" {
		t.Fatalf("order %v %v", f.order, f.renamed)
	}
	if b.Done = nil; b.Run() != nil || b.Done != nil {
		t.Fatal("the file was taken twice")
	}
}

// MISC-B2: a file that does not parse is renamed .refused and nothing is handed over; a file
// that cannot be renamed is not imported (it would come back at every run).
func TestBootImportRefusals(t *testing.T) {
	f := &fakeBoot{files: map[string][]byte{"/boot/firmware/nmb.conf": []byte("[iperf]\nduration = 20\nduration = 30\n")}}
	if r := importer(f).Run(); r.Result != "refused" || f.written != nil || f.renamed[0] != "/boot/firmware/nmb.conf>/boot/firmware/nmb.conf.refused" {
		t.Fatalf("duplicate key: %+v %v", r, f.renamed)
	}
	f = &fakeBoot{failRen: true, files: map[string][]byte{"/boot/nmb.conf": []byte("[web]\nlanguage = de\n")}}
	if r := importer(f).Run(); r.Result != "failed" || f.written != nil {
		t.Fatalf("read-only card: %+v", r)
	}
	f = &fakeBoot{files: map[string][]byte{"/boot/nmb.conf": make([]byte, bootConfMax+1)}}
	if r := importer(f).Run(); r.Result != "refused" || f.written != nil {
		t.Fatalf("too large: %+v", r)
	}
}

// MISC-B3: the strict reader refuses what is not plain INI of lower-case names.
func TestParseBootConfRefusals(t *testing.T) {
	for _, bad := range []string{"key = 1\n", "[Web]\nlanguage = de\n", "[web\nlanguage = de\n", "[web]\nLanguage = de\n",
		"[web]\nlanguage\n", "[web]\nlanguage = d\x01e\n", "[web]\nlanguage = de\x00\n", "[web]\nlanguage = \xff\n",
		"[web]\nlanguage = " + strings.Repeat("a", bootValueMax+1) + "\n", "[a.b]\nc = 1\n"} {
		if _, err := ParseBootConf([]byte(bad)); !errors.Is(err, ErrBootConf) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	var many strings.Builder
	many.WriteString("[s]\n")
	for i := range bootKeysMax + 1 {
		many.WriteString("k" + strconv.Itoa(i) + " = 1\n")
	}
	if _, err := ParseBootConf([]byte(many.String())); !errors.Is(err, ErrBootConf) {
		t.Errorf("more than %d keys: %v", bootKeysMax, err)
	}
	got, err := ParseBootConf([]byte("; c\n[web]\n  language =  de  \n\n"))
	if err != nil || len(got) != 1 || got[0] != (BootLine{Name: "web.language", Value: "de"}) {
		t.Fatalf("%+v %v", got, err)
	}
}

func FuzzParseBootConf(f *testing.F) {
	f.Add([]byte("[web]\nlanguage = de\r\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		lines, err := ParseBootConf(b)
		if err != nil {
			return
		}
		for _, l := range lines {
			if strings.ContainsAny(l.Name+l.Value, "\n\r\x00") || len(l.Value) > bootValueMax {
				t.Fatalf("kept %q", l)
			}
		}
	})
}

// MISC-B4: the machine reads only a regular file of the allowed size, never through a link.
func TestReadBootConfMachine(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "shadow")
	if err := os.WriteFile(secret, []byte("[web]\nlanguage = de\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "nmb.conf")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	if _, err := (Machine{}).ReadBootConf(link, bootConfMax); !errors.Is(err, errBootFile) {
		t.Fatalf("link: %v", err)
	}
	if _, err := (Machine{}).ReadBootConf(secret, 4); !errors.Is(err, errBootFile) {
		t.Fatalf("too large: %v", err)
	}
	if _, err := (Machine{}).ReadBootConf(filepath.Join(dir, "none"), bootConfMax); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if b, err := (Machine{}).ReadBootConf(secret, bootConfMax); err != nil || len(b) == 0 {
		t.Fatal(err)
	}
	if err := writeOwnedIn(dir, BootImportName, []byte("web.language = de\n")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(dir, BootImportName)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("handed-over file %v %v", fi, err)
	}
}
