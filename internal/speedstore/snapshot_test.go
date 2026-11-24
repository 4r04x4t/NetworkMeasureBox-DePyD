package speedstore

import (
	"sync"
	"testing"

	"nmb/internal/statefile"
)

// DIAG-1 round 2 (F3): Snapshot never waits on the store: while a write to a hanging stick holds
// the lock it gives the last snapshot (the facts of the stick before the write), and without one
// it says so; once the write is over it reads the store again.
func TestSnapshotDoesNotWait(t *testing.T) {
	st := newStick(t, true)
	clk := fakeClock(at())
	hang, entered, release := false, make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	open := st.open
	s := openStore(t, &stick{}, clk)
	s.o.Stick = func() (*statefile.Dir, error) {
		mu.Lock()
		h := hang
		mu.Unlock()
		if h {
			close(entered)
			<-release
		}
		return open()
	}
	s.Check()
	if _, _, ok := s.Snapshot(); !ok {
		t.Fatal("no snapshot with the store free")
	}
	want, _, _ := s.Snapshot()
	mu.Lock()
	hang = true
	mu.Unlock()
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		_, _ = s.Append(okRow(1000))
	}()
	<-entered
	f, _, ok := s.Snapshot()
	if !ok || f.ResultsStore != want.ResultsStore {
		t.Fatalf("snapshot while the stick hangs: %+v %v, want the last one %+v", f, ok, want)
	}
	close(release)
	<-wrote
	if _, _, ok := s.Snapshot(); !ok {
		t.Fatal("no snapshot after the write")
	}
}

// Without any snapshot yet, a held store gives none (the record then leaves the members out).
func TestSnapshotNoneYet(t *testing.T) {
	s := openStore(t, nil, fakeClock(at()))
	s.mu.Lock()
	_, _, ok := s.Snapshot()
	s.mu.Unlock()
	if ok {
		t.Fatal("a snapshot that was never taken")
	}
}
