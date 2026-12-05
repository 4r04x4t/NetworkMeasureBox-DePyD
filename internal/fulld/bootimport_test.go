//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/maint"
	"nmb/internal/web/api/config"
)

// fakeSetter is config.Area.SetOne: iperf.duration takes digits only.
type fakeSetter struct{ set []string }

func (f *fakeSetter) SetOne(name, text string) (config.SetResult, error) {
	if name == "iperf.duration" && strings.Trim(text, "0123456789") != "" {
		return config.SetResult{Key: name, Code: "invalid"}, nil
	}
	f.set = append(f.set, name+"="+text)
	return config.SetResult{Key: name, Changed: true}, nil
}

// MISC-B6: nmbd applies the handed-over lines once through the settings checks, refuses a
// secret and an unknown key, audits names only and removes the file.
func TestBootImportApplyOnce(t *testing.T) {
	dir := t.TempDir()
	text := "iperf.duration = 20\nnetwork.wifi_psk = hunter2hunter2\nno.key = 1\nweb.language = de\nBad Name\n"
	if err := os.WriteFile(filepath.Join(dir, maint.BootImportName), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	set := &fakeSetter{}
	var audits []string
	b := bootImport{dir: dir, set: set, keys: schema.Load(), audit: func(e string, n []string) { audits = append(audits, e+":"+strings.Join(n, ",")) }}
	b.run()
	if !slices.Equal(set.set, []string{"iperf.duration=20", "web.language=de"}) {
		t.Fatalf("set %v", set.set)
	}
	want := []string{"config_boot_import:iperf.duration,web.language",
		"config_boot_import_refused:network.wifi_psk:secret,no.key:unknown,?:unknown"}
	if !slices.Equal(audits, want) || strings.Contains(strings.Join(audits, ""), "hunter2") {
		t.Fatalf("audits %q", audits)
	}
	if _, err := os.Stat(filepath.Join(dir, maint.BootImportName)); !os.IsNotExist(err) {
		t.Fatal("the file was kept")
	}
	b.run()
	if len(set.set) != 2 || len(audits) != 2 {
		t.Fatal("applied twice")
	}
}

// MISC-B6: a link in place of the file is not followed out of the folder.
func TestBootImportNoLink(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	target := filepath.Join(out, "x")
	if err := os.WriteFile(target, []byte("web.language = de\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, maint.BootImportName)); err != nil {
		t.Fatal(err)
	}
	set := &fakeSetter{}
	bootImport{dir: dir, set: set, keys: schema.Load(), audit: func(string, []string) {}}.run()
	if len(set.set) != 0 {
		t.Fatalf("followed a link out of the folder: %v", set.set)
	}
}

// LEFTOVERS-1: the helper's hand-over files are read in nmbd's own folder (maint.SettingsDir),
// not in the root above it.
func TestHandOverFolderIsTheHelpers(t *testing.T) {
	if got := (Places{StateRoot: stateRoot}).stateFolder(); got != maint.SettingsDir {
		t.Fatalf("%s, the helper writes %s", got, maint.SettingsDir)
	}
	if (Places{}).stateFolder() != "" {
		t.Fatal("a folder without a root")
	}
}
