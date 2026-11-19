package specfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

// tree makes a repository and, beside it, a folder outside it with a secret file.
func tree(t *testing.T) (*Repo, string, string) {
	t.Helper()
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{filepath.Join(repo, "spec", "meta"), outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for p, s := range map[string]string{
		filepath.Join(repo, "spec", "meta", "a.json"): "{}\n",
		filepath.Join(outside, "secret.json"):         "{\"secret\": 1}\n",
	} {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r, repo, outside
}

func TestReadRefusesLinksAndEscapes(t *testing.T) {
	r, repo, outside := tree(t)
	if err := os.Symlink(outside, filepath.Join(repo, "spec", "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.json", filepath.Join(repo, "spec", "meta", "b.json")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"spec/out/secret.json", "spec/meta/b.json"} {
		if _, err := r.ReadFile(p, 100); !errors.Is(err, ErrLink) {
			t.Errorf("ReadFile(%s): %v, want a link refusal", p, err)
		}
	}
	for _, p := range []string{"../outside/secret.json", "spec/../spec/meta/a.json", "x/../../outside", "spec//meta/a.json", "spec/./meta/a.json", "", "spec/meta/a b.json"} {
		if _, err := r.ReadFile(p, 100); err == nil {
			t.Errorf("ReadFile(%q) read a path outside the grammar", p)
		}
	}
	if got, err := r.ReadFile("spec/meta/a.json", 100); err != nil || string(got) != "{}\n" {
		t.Fatalf("ReadFile: %q %v", got, err)
	}
	if _, err := r.ReadFile("spec/meta/a.json", 2); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("size limit: %v", err)
	}
}

func TestWalkFlagsLinks(t *testing.T) {
	r, repo, outside := tree(t)
	if err := os.Symlink(outside, filepath.Join(repo, "spec", "out")); err != nil {
		t.Fatal(err)
	}
	got, err := r.Walk("spec")
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{{Path: "spec/meta/a.json"}, {Path: "spec/out", Link: true}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("Walk: %+v, want %+v (the link is listed, never followed)", got, want)
	}
	if none, err := r.Walk("web"); err != nil || len(none) != 0 {
		t.Fatalf("Walk of a missing folder: %v %v", none, err)
	}
}

func TestWriteReplacesLinkNeverFollows(t *testing.T) {
	r, repo, outside := tree(t)
	link := filepath.Join(repo, "spec", "meta", "c.json")
	if err := os.Symlink(filepath.Join(outside, "secret.json"), link); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile("spec/meta/c.json", []byte("x")); !errors.Is(err, ErrLink) {
		t.Fatalf("WriteFile over a link: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "secret.json")); string(b) != "{\"secret\": 1}\n" { // #nosec G304 -- a file of this test's own temporary or testdata folder
		t.Fatalf("the file outside the root changed: %q", b)
	}
	if err := r.WriteFile("spec/new/d.json", []byte("{}\n")); err != nil {
		t.Fatal(err)
	}
	if b, err := r.ReadFile("spec/new/d.json", 10); err != nil || string(b) != "{}\n" {
		t.Fatalf("written file: %q %v", b, err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "spec", "lnk")); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile("spec/lnk/e.json", []byte("x")); !errors.Is(err, ErrLink) {
		t.Fatalf("WriteFile through a linked folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "e.json")); !os.IsNotExist(err) {
		t.Fatalf("a file was written outside the root: %v", err)
	}
}

// A FIFO at a path is refused at once, never opened to wait for a writer (it would stop the tool
// for good); a device or a socket is refused the same way.
func TestReadRefusesFIFO(t *testing.T) {
	r, repo, _ := tree(t)
	if err := syscall.Mkfifo(filepath.Join(repo, "spec", "fifo.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() {
		_, err := r.ReadFile("spec/fifo.json", 100)
		done <- err
		_, err = r.ReadHead("spec/fifo.json", 10)
		done <- err
	}()
	hung := tier.RealDeadline(t, 20*time.Second)
	for range 2 {
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "not a regular file") {
				t.Fatalf("a FIFO read: %v", err)
			}
		case <-hung.Done():
			t.Fatal("reading a FIFO waited for a writer")
		}
	}
}

// A walk stops after its bound of entries, folders counted too: a tree of empty folders cannot
// make it run without end.
func TestWalkBounded(t *testing.T) {
	r, repo, _ := tree(t)
	deep := filepath.Join(repo, "spec", "a", "b", "c", "d", "e", "f")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	r.walkMax = 5
	if _, err := r.Walk("spec"); err == nil || !strings.Contains(err.Error(), "more than 5 entries") {
		t.Fatalf("a walk over eight folders and one file with a bound of 5: %v", err)
	}
	r.walkMax = MaxWalk
	if entries, err := r.Walk("spec"); err != nil || len(entries) != 1 {
		t.Fatalf("walk: %v %v", entries, err)
	}
}

// A temporary file left by a killed run does not block the next write, and a write whose rename
// fails leaves no temporary file behind.
func TestWriteLeavesNoTemporary(t *testing.T) {
	r, repo, _ := tree(t)
	if err := os.WriteFile(filepath.Join(repo, "spec", "meta", "a.json.specfs-new"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile("spec/meta/a.json", []byte("{}\n")); err != nil {
		t.Fatalf("a write beside a stale temporary file: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "spec", "dir", "full"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile("spec/dir", []byte("x")); err == nil {
		t.Fatal("a file written over a folder that is not empty")
	}
	left, _ := filepath.Glob(filepath.Join(repo, "spec", "dir.specfs-*"))
	if len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}
