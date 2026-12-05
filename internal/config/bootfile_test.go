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
	if _, err := b.Read(linkDir, 1024); !errors.Is(err, ErrBootFile) {
		t.Fatalf("link: %v", err)
	}
	if _, err := b.Read(plainDir, 4); !errors.Is(err, ErrBootFile) {
		t.Fatalf("too large: %v", err)
	}
	if _, err := b.Read(other, 1024); !errors.Is(err, ErrBootFile) {
		t.Fatalf("not a given folder: %v", err)
	}
	if _, err := b.Read(noneDir, 1024); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if got, err := b.Read(plainDir, 1024); err != nil || string(got) != string(text) {
		t.Fatal(err)
	}
	if err := b.Retire(other, true); !errors.Is(err, ErrBootFile) {
		t.Fatalf("retired in another folder: %v", err)
	}
	if err := b.Retire(plainDir, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(plainDir, FileName+bootSuffixImported)); err != nil {
		t.Fatal("not retired as imported")
	}
}
