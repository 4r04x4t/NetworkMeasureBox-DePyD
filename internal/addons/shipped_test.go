//go:build !router

package addons

import (
	"errors"
	"nmb/internal/testbed/tier"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, body string) {
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
}

// ReadShipped keeps only grammar names, regular files and bounded sizes; a signature of the
// wrong size is no signature; nothing blocks on a FIFO.
func TestReadShippedRefusals(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "navy.json", "{}")
	write(t, dir, "navy.json.sig", strings.Repeat("s", 64))
	write(t, dir, "big.json", strings.Repeat("x", 101))
	write(t, dir, "short.json", "{}")
	write(t, dir, "short.json.sig", "s")
	write(t, dir, ".hidden.json", "{}")
	write(t, dir, "Upper.json", "{}")
	write(t, dir, "x.css", "{}")
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.json"), 0o755); err != nil { // #nosec G301 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan []Shipped, 1)
	go func() {
		got, err := ReadShipped(dir, 100, 64)
		if err != nil {
			t.Error(err)
		}
		done <- got
	}()
	var got []Shipped
	select {
	case got = <-done:
	case <-tier.RealDeadline(t, 5*time.Second).Done():
		t.Fatal("blocked on a FIFO")
	}
	if len(got) != 2 || got[0].Name != "navy.json" || len(got[0].Sig) != 64 || got[1].Name != "short.json" || got[1].Sig != nil {
		t.Fatalf("got %+v", got)
	}
	if none, err := ReadShipped(filepath.Join(dir, "missing"), 100, 64); none != nil || err != nil {
		t.Fatal("a missing folder is no file")
	}
}

func TestShippedNameAndRoot(t *testing.T) {
	for _, n := range []string{"../a.json", "a.json.sig", "a", ".a.json", "a/b.json", "a.JSON", strings.Repeat("a", 33) + ".json"} {
		if ValidShippedName(n) {
			t.Errorf("%q passed", n)
		}
	}
	if !ValidShippedName("gaming-router.nmbtheme") || !ValidShippedName("navy.json") {
		t.Error("a good name was refused")
	}
	if ShippedRoot(func(string) bool { return true }) != ShippedLocal || ShippedRoot(func(string) bool { return false }) != ShippedUsr {
		t.Error("root")
	}
}

// ReadRootRegular refuses a file root does not own (the test runs as a user).
func TestReadRootRegular(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.json", "{}")
	if _, err := ReadRootRegular(filepath.Join(dir, "a.json"), 10); os.Getuid() != 0 && !errors.Is(err, ErrNotRegular) {
		t.Fatalf("a user's file passed: %v", err)
	}
	if _, err := ReadRegular(filepath.Join(dir, "a.json"), 1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("size: %v", err)
	}
}
