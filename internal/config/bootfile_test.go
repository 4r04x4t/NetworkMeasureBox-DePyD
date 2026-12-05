package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// MISC-B4: the card's file is read only as FileName in a given folder, as a regular file of the
// allowed size, never through a link; it is retired next to itself, never in another folder.
func TestBootFiles(t *testing.T) {
	root := t.TempDir()
	linkDir, plainDir, noneDir, other := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c"), filepath.Join(root, "d")
	for _, d := range []string{linkDir, plainDir, noneDir, other} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	text := []byte("[web]\nlanguage = de\n")
	for _, d := range []string{plainDir, other} {
		if err := os.WriteFile(filepath.Join(d, FileName), text, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(other, FileName), filepath.Join(linkDir, FileName)); err != nil {
		t.Fatal(err)
	}
	b := BootFiles{Dirs: []string{linkDir, plainDir, noneDir}}
	if _, err := b.Read(linkDir, FileName, 1024); !errors.Is(err, ErrBootFile) {
		t.Fatalf("link: %v", err)
	}
	if _, err := b.Read(plainDir, FileName, 4); !errors.Is(err, ErrBootFile) {
		t.Fatalf("too large: %v", err)
	}
	if _, err := b.Read(other, FileName, 1024); !errors.Is(err, ErrBootFile) {
		t.Fatalf("not a given folder: %v", err)
	}
	if _, err := b.Read(noneDir, FileName, 1024); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if got, err := b.Read(plainDir, FileName, 1024); err != nil || string(got) != string(text) {
		t.Fatal(err)
	}
	if err := b.Retire(other, FileName, true); !errors.Is(err, ErrBootFile) {
		t.Fatalf("retired in another folder: %v", err)
	}
	if err := b.Retire(plainDir, FileName, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(plainDir, FileName+bootSuffixImported)); err != nil {
		t.Fatal("not retired as imported")
	}
}

// GAPS-LAST: Python's nmb.ini is read and retired with the same rules; no other name is taken
// (a path in the name, another file of the folder).
func TestBootFilesIni(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{IniFileName, "secrets.txt"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("[web]\nlanguage = de\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b := BootFiles{Dirs: []string{dir}}
	if got, err := b.Read(dir, IniFileName, 1024); err != nil || string(got) != "[web]\nlanguage = de\n" {
		t.Fatalf("ini: %q %v", got, err)
	}
	for _, n := range []string{"secrets.txt", "../" + filepath.Base(dir) + "/" + IniFileName, "", "nmb.INI"} {
		if _, err := b.Read(dir, n, 1024); !errors.Is(err, ErrBootFile) {
			t.Errorf("name %q: %v", n, err)
		}
		if err := b.Retire(dir, n, true); !errors.Is(err, ErrBootFile) {
			t.Errorf("retire %q: %v", n, err)
		}
	}
	if err := b.Retire(dir, IniFileName, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, IniFileName+bootSuffixRefused)); err != nil {
		t.Fatal("not retired")
	}
}
