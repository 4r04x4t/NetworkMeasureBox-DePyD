//go:build !router

package update

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// applyBed: a staged release in a private folder and an installed binary in a test root.
type applyBed struct {
	a        *Applier
	bin      string
	old      []byte
	restarts int
	healthy  bool
	selfErr  error
	sleeps   time.Duration
}

func newApplyBed(t *testing.T, edit func(*Manifest)) (*applyBed, release) {
	t.Helper()
	pub, priv := testKey(1)
	r := makeRelease(t, priv, edit)
	s := stager(t, []ed25519.PublicKey{pub}, serve(r))
	if _, err := s.Stage(context.Background()); err != nil {
		t.Fatal(err)
	}
	b := &applyBed{bin: filepath.Join(t.TempDir(), "nmbd"), old: []byte("#!made-up old nmbd\n"), healthy: true}
	if err := os.WriteFile(b.bin, b.old, 0o755); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	b.a = &Applier{StageDir: s.Dir, Bin: b.bin, Keys: []ed25519.PublicKey{pub}, Arch: "amd64",
		Installed: Installed{Commit: oldCommit, Time: oldTime},
		SelfTest:  func(context.Context, string, string) error { return b.selfErr },
		Restart:   func(context.Context) error { b.restarts++; return nil },
		Healthy:   func(context.Context, string) bool { return b.healthy },
		Sleep:     func(_ context.Context, d time.Duration) error { b.sleeps += d; return nil },
		Now:       func() time.Time { return oldTime }}
	return b, r
}

func TestApplyGood(t *testing.T) {
	b, r := newApplyBed(t, nil)
	if err := b.a.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(b.bin); string(got) != string(r.bins["nmbd-amd64"]) {
		t.Fatal("new binary not installed")
	}
	if fi, _ := os.Stat(b.bin); fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if prev, _ := os.ReadFile(b.bin + ".previous"); string(prev) != string(b.old) {
		t.Fatal("previous not kept")
	}
	if b.restarts != 1 {
		t.Fatalf("restarts %d", b.restarts)
	}
	if st := ReadStatus(b.a.StageDir); st.State != StateDone || st.Commit != newCommit {
		t.Fatalf("status %+v", st)
	}
	if _, err := os.Stat(filepath.Join(b.a.StageDir, ReadyName)); !os.IsNotExist(err) {
		t.Fatal("ready not consumed")
	}
	if err := b.a.Apply(context.Background()); err == nil {
		t.Fatal("applied twice")
	}
}

// A build that answers healthy once and then dies is rolled back.
func TestApplyNeedsHealthInARow(t *testing.T) {
	b, _ := newApplyBed(t, nil)
	n := 0
	b.a.Healthy = func(context.Context, string) bool { n++; return n%2 == 1 }
	if err := b.a.Apply(context.Background()); !errors.Is(err, errRolledBack) {
		t.Fatalf("flapping build kept: %v", err)
	}
}

// REQ-PP-0157: no health within 90 s: the previous binary is back and nmbd restarted.
func TestApplyRollsBack(t *testing.T) {
	b, _ := newApplyBed(t, nil)
	b.healthy = false
	err := b.a.Apply(context.Background())
	if !errors.Is(err, errRolledBack) {
		t.Fatalf("err %v", err)
	}
	if got, _ := os.ReadFile(b.bin); string(got) != string(b.old) {
		t.Fatal("previous binary not restored")
	}
	if b.restarts != 2 || b.sleeps < HealthWait {
		t.Fatalf("restarts %d, waited %v", b.restarts, b.sleeps)
	}
	if st := ReadStatus(b.a.StageDir); st.State != StateRolledBack {
		t.Fatalf("status %+v", st)
	}
}

func TestApplyRefusals(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, b *applyBed){
		"no key":    func(_ *testing.T, b *applyBed) { b.a.Keys = nil },
		"wrong key": func(_ *testing.T, b *applyBed) { k, _ := testKey(9); b.a.Keys = []ed25519.PublicKey{k} },
		"damaged binary": func(t *testing.T, b *applyBed) {
			p := filepath.Join(b.a.StageDir, BinaryName)
			d, _ := os.ReadFile(p) // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
			d[0] ^= 1
			if err := os.WriteFile(p, d, 0o600); err != nil { // #nosec G703 -- a path inside the test's temp folder
				t.Fatal(err)
			}
		},
		"ready of another release": func(t *testing.T, b *applyBed) {
			if err := os.WriteFile(filepath.Join(b.a.StageDir, ReadyName), []byte(oldCommit+" x\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"symlinked binary": func(t *testing.T, b *applyBed) {
			p := filepath.Join(b.a.StageDir, BinaryName)
			_ = os.Remove(p)
			if err := os.Symlink(b.bin, p); err != nil {
				t.Fatal(err)
			}
		},
		"open folder": func(t *testing.T, b *applyBed) {
			if err := os.Chmod(b.a.StageDir, 0o755); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
				t.Fatal(err)
			}
		},
		"self-test":         func(_ *testing.T, b *applyBed) { b.selfErr = errors.New("exit 2") },
		"already installed": func(_ *testing.T, b *applyBed) { b.a.Installed.Commit = newCommit },
	} {
		t.Run(name, func(t *testing.T) {
			b, _ := newApplyBed(t, nil)
			spoil(t, b)
			if err := b.a.Apply(context.Background()); err == nil {
				t.Fatal("applied")
			}
			if got, _ := os.ReadFile(b.bin); string(got) != string(b.old) {
				t.Fatal("installed binary changed")
			}
			if b.restarts != 0 {
				t.Fatal("restarted")
			}
			if _, err := os.Stat(b.bin + ".new"); !os.IsNotExist(err) {
				t.Fatal("left a .new")
			}
		})
	}
}
