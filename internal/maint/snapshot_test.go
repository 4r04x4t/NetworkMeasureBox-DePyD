//go:build !router

package maint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSnapshotMirror(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	fat := true
	m := SnapshotMirror{SrcDir: src, Dir: dst, FAT: func(string) bool { return fat }}
	if ok, err := m.Run(); ok || err != nil {
		t.Fatal("no snapshot yet:", ok, err)
	}
	write := func(s string, at time.Time) {
		p := filepath.Join(src, SnapshotSrc)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Now().Add(-time.Hour)
	write("one", t0)
	if ok, err := m.Run(); !ok || err != nil {
		t.Fatal("first copy:", ok, err)
	}
	if ok, _ := m.Run(); ok {
		t.Fatal("copied an unchanged snapshot again")
	}
	write("two", time.Now().Add(time.Minute))
	if ok, err := m.Run(); !ok || err != nil {
		t.Fatal("newer copy:", ok, err)
	}
	got, _ := os.ReadFile(filepath.Join(dst, BootSnapshot))
	prev, _ := os.ReadFile(filepath.Join(dst, bootSnapshotOld))
	if string(got) != "two" || string(prev) != "one" {
		t.Fatalf("card: %q prev %q", got, prev)
	}
	fat = false
	write("three", time.Now().Add(2*time.Minute))
	if ok, _ := m.Run(); ok {
		t.Fatal("wrote without a FAT mount")
	}
}

func TestSnapshotRefused(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	m := SnapshotMirror{SrcDir: src, Dir: dst, FAT: func(string) bool { return true }}
	if err := os.WriteFile(filepath.Join(src, SnapshotSrc), []byte(strings.Repeat("x", SnapshotMax+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Run(); err == nil {
		t.Fatal("oversized file copied")
	}
	secret := filepath.Join(t.TempDir(), "shadow")
	_ = os.WriteFile(secret, []byte("root:x"), 0o600)
	_ = os.Remove(filepath.Join(src, SnapshotSrc))
	if err := os.Symlink(secret, filepath.Join(src, SnapshotSrc)); err != nil {
		t.Fatal(err)
	}
	if ok, err := m.Run(); ok || err == nil {
		t.Fatal("a link was followed")
	}
	if _, err := os.Stat(filepath.Join(dst, BootSnapshot)); err == nil {
		t.Fatal("card written")
	}
}
