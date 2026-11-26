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

// KF-0506: a count and a row that waited on a stick that hangs while the stop sealed the store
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
	s.mu.Lock()
	rows, _ := s.mem.page(0, MaxPageRows)
	s.mu.Unlock()
	if len(rows) != 1 || rows[0].TS != 2000 {
		t.Fatalf("rows in memory: %+v", rows)
	}
}

// KF-0506: after Close nothing reaches the stick: not a count, not a row, and Check does not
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
