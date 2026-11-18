package statefile

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"nmb/internal/testbed/tier"
)

// T-C03-76 (O-F04-340), on go1.27.4: the checked-descriptor primitive refuses a symbolic link at
// the name, at the temporary name and as the folder itself, a hard-linked file, a file of
// another owner, a FIFO in place of the file (the read returns at once) and a name with "/" or
// "..". The other-owner case is the unit-tier form: the rule expects another uid than the file's
// (two real users need F-06b's namespace tier).
func TestPrimitiveRefusesPlantedEntries(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(f.paths.Base(), "outside.json")
	if err := os.WriteFile(outside, []byte(`{"secret":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("link-at-name", func(t *testing.T) { linkAtName(t, f, outside) })
	t.Run("link-at-temp-name", func(t *testing.T) { linkAtTempName(t, f, outside) })
	t.Run("link-as-folder", func(t *testing.T) { linkAsFolder(t, f) })
	t.Run("hard-link", func(t *testing.T) {
		if err := os.Link(outside, filepath.Join(f.path, "hard.json")); err != nil {
			t.Fatal(err)
		}
		_, err := f.dir.Read("hard.json", fileRule())
		wantReason(t, err, ReasonNotRegular)
	})
	t.Run("other-owner", func(t *testing.T) {
		if err := f.dir.WriteAtomic("mine.json", []byte("{}"), fileRule()); err != nil {
			t.Fatal(err)
		}
		r := fileRule()
		r.UID = someoneElse()
		_, err := f.dir.Read("mine.json", r)
		wantReason(t, err, ReasonWrongOwner)
	})
	t.Run("fifo", func(t *testing.T) { fifoDoesNotBlock(t, f) })
	t.Run("bad-names", func(t *testing.T) { badNames(t, f) })
}

func linkAtName(t *testing.T, f fixture, outside string) {
	if err := os.Symlink(outside, filepath.Join(f.path, "link.json")); err != nil {
		t.Fatal(err)
	}
	_, err := f.dir.Read("link.json", fileRule())
	wantReason(t, err, ReasonNotRegular)
	_, err = f.dir.OpenAppend("link.json", fileRule())
	wantReason(t, err, ReasonNotRegular)
	if err := f.dir.WriteAtomic("link.json", []byte("{}"), fileRule()); err != nil {
		t.Fatalf("a write over a link replaces the link: %v", err)
	}
	if st := stat(t, filepath.Join(f.path, "link.json")); st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		t.Fatal("the link was not replaced by a regular file")
	}
	if got, _ := os.ReadFile(outside); !bytes.Equal(got, []byte(`{"secret":"x"}`)) { // #nosec G304 -- the test's own throwaway file
		t.Fatalf("the link's target was changed: %q", got)
	}
}

func linkAtTempName(t *testing.T, f fixture, outside string) {
	rnd := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	ops := &failOps{rnd: rnd, dirfd: f.dir.fd}
	var fixed [tempRandBytes]byte
	copy(fixed[:], rnd)
	tmp := tempName("tmp.json", ops.Pid(), fixed)
	if err := os.Symlink(outside, filepath.Join(f.path, tmp)); err != nil {
		t.Fatal(err)
	}
	err := withOps(f.dir, ops).WriteAtomic("tmp.json", []byte("{}"), fileRule())
	wantReason(t, err, ReasonExists)
	if got, _ := os.ReadFile(outside); !bytes.Equal(got, []byte(`{"secret":"x"}`)) { // #nosec G304 -- the test's own throwaway file
		t.Fatalf("the planted link's target was written: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(f.path, "tmp.json")); !os.IsNotExist(err) {
		t.Fatal("a refused write created the file")
	}
}

func linkAsFolder(t *testing.T, f fixture) {
	real := filepath.Join(f.paths.Base(), "elsewhere")
	mkdirMode(t, real, 0o750)
	statePath, _ := f.paths.Dir("STATE")
	if err := os.Symlink(real, filepath.Join(statePath, "linked")); err != nil {
		t.Fatal(err)
	}
	_, err := f.root.Sub("linked", compRule())
	wantReason(t, err, ReasonBadFolder)
	_, err = OpenRoot("STATE", filepath.Join(statePath, "linked"), rootRule())
	wantReason(t, err, ReasonBadFolder)
}

// fifoDoesNotBlock: the read and the append of a FIFO return at once. When an open blocks (a
// read or write open of a FIFO without O_NONBLOCK waits for the other end) the test fails at its
// real deadline, and the blocked open is let go by opening the FIFO for both ends (review round
// 2, security minor 9: it hung until go test's own timeout).
func fifoDoesNotBlock(t *testing.T, f fixture) {
	path := filepath.Join(f.path, "fifo.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan [2]error, 1)
	go func() {
		_, rerr := f.dir.Read("fifo.json", fileRule())
		_, aerr := f.dir.OpenAppend("fifo.json", fileRule())
		done <- [2]error{rerr, aerr}
	}()
	select {
	case errs := <-done:
		wantReason(t, errs[0], ReasonNotRegular)
		wantReason(t, errs[1], ReasonNotRegular)
	case <-tier.RealDeadline(t, 10*time.Second).Done():
		both, err := os.OpenFile(path, os.O_RDWR, 0) // #nosec G304 -- the test's own FIFO; O_RDWR never blocks
		if err == nil {
			<-done
			_ = both.Close()
		}
		t.Fatal("the FIFO blocked")
	}
}

func badNames(t *testing.T, f fixture) {
	for _, name := range []string{"", ".", "..", "../x", "a/b", "/x", ".hidden", "a\x00b",
		string(bytes.Repeat([]byte("a"), MaxNameBytes+1)), "naïve"} {
		_, err := f.dir.Read(name, fileRule())
		wantReason(t, err, ReasonBadName)
		wantReason(t, f.dir.WriteAtomic(name, []byte("{}"), fileRule()), ReasonBadName)
		wantReason(t, f.dir.Remove(name), ReasonBadName)
		_, err = f.dir.OpenAppend(name, fileRule())
		wantReason(t, err, ReasonBadName)
		_, err = f.root.Sub(name, compRule())
		wantReason(t, err, ReasonBadName)
		_, err = f.dir.Lstat(name)
		wantReason(t, err, ReasonBadName)
	}
}
