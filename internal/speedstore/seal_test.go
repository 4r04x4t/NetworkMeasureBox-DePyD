package speedstore

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"nmb/internal/statefile"
)

// hangingStick is a mounted stick whose look at the mount waits, once armed, until release.
type hangingStick struct {
	st      *stick
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func newHangingStick(t *testing.T) *hangingStick {
	t.Helper()
	return &hangingStick{st: newStick(t, true), entered: make(chan struct{}, 8), release: make(chan struct{})}
}

func (h *hangingStick) open() (*statefile.Dir, error) {
	if h.armed.Load() {
		h.entered <- struct{}{}
		<-h.release
	}
	return h.st.open()
}

// stickFiles is every file of the stick's folder with its content.
func stickFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name())) // #nosec G304 -- the test's folder
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func wantSameFiles(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: the stick has %d files, had %d", what, len(got), len(want))
	}
	for name, text := range want {
		if got[name] != text {
			t.Fatalf("%s: the stick's %s was written", what, name)
		}
	}
}

// KF-0508: a count and a row that waited on a stick that hangs while the stop sealed the store
// are kept in memory and start no write to the stick once the stick answers (the daemon's stop
// has returned by then). Fails without Seal's look in stickHere: usage.json is then made and the
// ring gets the row after the seal.
func TestSealStopsWritesThatWaitedOnTheStick(t *testing.T) {
	h := newHangingStick(t)
	s, err := Open(Options{Clock: fakeClock(at()), Stick: h.open, StickRule: fileRule()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.AddUsage("eth0.2", 1000); err != nil { // the counters live on the stick
		t.Fatal(err)
	}
	before := stickFiles(t, h.st.path)
	if before[usageName] == "" {
		t.Fatalf("no %s on the stick before the stop: %v", usageName, before)
	}
	h.armed.Store(true)
	done := make(chan error, 1)
	go func() {
		err := s.AddUsage("eth0.2", 500)
		if _, e := s.Append(okRow(2000)); err == nil {
			err = e
		}
		done <- err
	}()
	<-h.entered // the count looks at the mount under the store's lock
	s.Seal()    // does not wait on that lock
	close(h.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wantSameFiles(t, "after the seal", stickFiles(t, h.st.path), before)
	if u, _ := s.UsageView(); u.DayBytes != 1500 {
		t.Fatalf("day bytes in memory %d, want 1500", u.DayBytes)
	}
	wantSealedView(t, s, 2000)
}

// wantSealedView: a sealed store says where its rows and counts go now (memory), and its page is
// memory's, with the row of ts last.
func wantSealedView(t *testing.T, s *Store, ts int64) {
	t.Helper()
	f := s.Facts()
	if f.ResultsStore != PlaceMemory || f.UsageStore != PlaceMemory || !f.UsageResetAtBoot || !f.ResultsLostAtRestart {
		t.Fatalf("facts of a sealed store: %+v", f)
	}
	p, err := s.Rows(0, MaxPageRows)
	if err != nil || p.Store != PlaceMemory || len(p.Rows) == 0 || p.Rows[len(p.Rows)-1].TS != ts {
		t.Fatalf("page of a sealed store: %+v, %v", p, err)
	}
}

// KF-0508: a sealed store does not look at the mount any more (a look can hang as a write can):
// not for a count, a row or the minute's check. Fails without the first look at the seal in
// stickHere and in Check.
func TestSealedStoreLeavesTheMountAlone(t *testing.T) {
	st := newStick(t, true)
	var looks atomic.Int64
	s, err := Open(Options{Clock: fakeClock(at()), StickRule: fileRule(),
		Stick: func() (*statefile.Dir, error) { looks.Add(1); return st.open() }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if _, err := s.Append(okRow(1000)); err != nil {
		t.Fatal(err)
	}
	if f := s.Facts(); f.ResultsStore != PlaceUSB || f.UsageStore != PlaceUSB {
		t.Fatalf("facts before the seal: %+v", f)
	}
	before := stickFiles(t, st.path)
	s.Seal()
	looks.Store(0)
	if err := s.AddUsage("eth0.2", 500); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(okRow(2000)); err != nil {
		t.Fatal(err)
	}
	s.Check()
	if n := looks.Load(); n != 0 {
		t.Fatalf("the sealed store looked at the mount %d times", n)
	}
	wantSameFiles(t, "after the seal", stickFiles(t, st.path), before)
	wantSealedView(t, s, 2000)
}

// KF-0508: the minute's check that found a new stick while the stop sealed the store opens
// nothing on it: no ring, no rows of memory, no counters. Fails without the second look at the
// seal in Check (the rows in memory were then written to the stick after the seal).
func TestSealWhileTheCheckLooksAtANewStick(t *testing.T) {
	h := newHangingStick(t)
	h.st.mounted = false
	s, err := Open(Options{Clock: fakeClock(at()), Stick: h.open, StickRule: fileRule()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if _, err := s.Append(okRow(1000)); err != nil {
		t.Fatal(err)
	}
	if err := s.AddUsage("eth0.2", 1000); err != nil {
		t.Fatal(err)
	}
	h.st.mounted = true // the stick comes
	h.armed.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Check()
	}()
	<-h.entered
	s.Seal()
	close(h.release)
	<-done
	if files := stickFiles(t, h.st.path); len(files) != 0 {
		t.Fatalf("the new stick was written after the seal: %d files", len(files))
	}
	wantSealedView(t, s, 1000)
}

// KF-0508: a usage write that was killed left its temporary file on the stick; the store
// removes it when it opens the stick (at its start, or when the stick comes), and leaves the
// temporary file of the other writer of that folder (the outage engine's state file) alone.
// Fails without SweepOf in Check.
func TestStaleUsageTempIsSweptFromTheStick(t *testing.T) {
	for _, late := range []bool{false, true} {
		st := newStick(t, !late)
		stale := "." + usageName + ".4242.0123456789abcdef.tmp"
		other := ".outage-state.json.4242.0123456789abcdef.tmp"
		for _, n := range []string{stale, other} {
			if err := os.WriteFile(filepath.Join(st.path, n), []byte("{half"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		s, err := Open(Options{Clock: fakeClock(at()), Stick: st.open, StickRule: fileRule()})
		if err != nil {
			t.Fatal(err)
		}
		if late {
			if _, err := os.Lstat(filepath.Join(st.path, stale)); err != nil {
				t.Fatalf("late %v: swept from a stick that is not mounted: %v", late, err)
			}
			st.mounted = true
			s.Check()
		}
		s.Close()
		files := stickFiles(t, st.path)
		if _, there := files[stale]; there {
			t.Fatalf("late %v: the stale temporary file is still on the stick", late)
		}
		if _, there := files[other]; !there {
			t.Fatalf("late %v: another writer's temporary file was taken away", late)
		}
	}
}

// KF-0508: after Close nothing reaches the stick: not a count, not a row, and Check does not
// open it again. Fails without the seal in Close (the count went to the closed folder, and the
// next Check opened the stick and wrote the counters).
func TestNoStickWriteAfterClose(t *testing.T) {
	h := newHangingStick(t)
	s, err := Open(Options{Clock: fakeClock(at()), Stick: h.open, StickRule: fileRule()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddUsage("eth0.2", 1000); err != nil {
		t.Fatal(err)
	}
	before := stickFiles(t, h.st.path)
	s.Close()
	if err := s.AddUsage("eth0.2", 500); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(okRow(2000)); err != nil {
		t.Fatal(err)
	}
	s.Check()
	wantSameFiles(t, "after the close", stickFiles(t, h.st.path), before)
	if f, _, _ := s.Snapshot(); len(f.Errors) != 0 {
		t.Fatalf("errors after the close: %v", f.Errors)
	}
}
