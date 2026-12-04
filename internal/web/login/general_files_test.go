//go:build !router

package login

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The general login's own file: root's commands, an invalid file, the exclusive write and
// the clearing order (helpers in general_test.go).

func TestRootCommandsClearOwnFile(t *testing.T) {
	b := newGBed(t)
	b.writeOwn("own password 123")
	d := ClientDeps{In: bytes.NewReader([]byte(testPassword + "\n")), Path: b.root, Owner: self(), Random: (&seq{}).read, Iter: minIterations}
	if r := SetRoot(d, b.own); r != "" {
		t.Fatal(r)
	}
	if _, err := os.Lstat(b.own); !os.IsNotExist(err) || b.g.Source() != SourceRoot {
		t.Fatal("--web-password left the own file")
	}
	b.writeOwn("own password 123")
	if r := ClearAll(d, b.own); r != "" {
		t.Fatal(r)
	}
	if b.g.Source() != SourceDefault {
		t.Fatalf("after clear: %s", b.g.Source())
	}
}

// Review M1: live sessions end when a login file becomes invalid.
func TestInvalidFileEndsSessions(t *testing.T) {
	b := newGBed(t)
	b.writeOwn(testPassword)
	tok := b.session(testPassword)
	spoil(t, b.own, "format")
	b.clk.Advance(recheckEvery)
	if b.g.Check(tok) {
		t.Fatal("a session outlived its login file becoming invalid")
	}
	b.writeOwn(testPassword)
	b.clk.Advance(recheckEvery)
	if b.g.Check(tok) {
		t.Fatal("the session came back with a valid file")
	}
}

// Review M2: the temporary file is created exclusively and without following a link: a link or
// a file planted after the stale one was removed makes the write fail, the link's target kept.
func TestWriteOwnExclusiveNoFollow(t *testing.T) {
	b := newGBed(t)
	target := filepath.Join(b.dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	plants := map[string]func(tmp string){
		"symlink": func(tmp string) { _ = os.Symlink(target, tmp) },
		"file":    func(tmp string) { _ = os.WriteFile(tmp, []byte("planted"), 0o600) },
	}
	for name, plant := range plants {
		if err := writeOwn(b.own, []byte("line\n"), plant); err == nil {
			t.Fatalf("%s planted at the temporary path: the write went on", name)
		}
		if raw, _ := os.ReadFile(target); string(raw) != "keep" { // #nosec G304 -- the test's own temporary file
			t.Fatalf("%s: the target was written", name)
		}
		if _, err := os.Lstat(b.own); !os.IsNotExist(err) {
			t.Fatalf("%s: the login file was made", name)
		}
		_ = os.Remove(b.own + ".new")
	}
}

// Review M4: from a peer that does not meet D5(a) the factory password is a wrong current one.
func TestChangeDefaultNeedsAllowedPeer(t *testing.T) {
	b := newGBed(t)
	tok := b.session(DefaultPassword)
	b.clk.Advance(hashSpacing)
	a := b.g.Change(peerA, tok, []byte(DefaultPassword), []byte("a brand new password"), false)
	if a.Result != ChangeBadCurrent || b.g.Source() != SourceDefault || b.g.Stats().Failed != 1 {
		t.Fatalf("%+v, source %s, %d failures", a, b.g.Source(), b.g.Stats().Failed)
	}
}

// Review M7: --web-password-clear removes the own file first; when root's file cannot be removed
// root's file still decides (the own password is not promoted).
func TestClearAllOwnFirst(t *testing.T) {
	b := newGBed(t)
	rootDir := filepath.Join(b.dir, "etc")
	if err := os.Mkdir(rootDir, 0o700); err != nil {
		t.Fatal(err)
	}
	b.root = filepath.Join(rootDir, "web-login")
	b.g.rootPath = b.root
	b.writeRoot(testPassword)
	b.writeOwn("own password 123")
	if err := os.Chmod(rootDir, 0o500); err != nil { // #nosec G302 -- root's file cannot be removed
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(rootDir, 0o700) }) // #nosec G302 -- restored
	d := ClientDeps{Path: b.root, Owner: self()}
	if r := ClearAll(d, b.own); r == "" {
		t.Fatal("clear reported success")
	}
	if _, err := os.Lstat(b.own); !os.IsNotExist(err) || b.g.Source() != SourceRoot {
		t.Fatalf("after a failed clear: own file %v, source %s", err, b.g.Source())
	}
}
