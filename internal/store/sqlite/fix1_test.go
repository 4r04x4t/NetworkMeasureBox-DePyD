package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/store"
)

// B1: Close while reads run: no race, no crash; reads after Close are ErrUnavailable (closed).
func TestCloseDuringReads(t *testing.T) {
	b := newBed(t)
	s, err := Open(b.opts())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		if _, err := s.AddEvent(t.Context(), store.Event{TS: t0.Add(time.Duration(i) * time.Millisecond), Severity: "info", Source: "db", Kind: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	started := make(chan struct{}, 6)
	for range 6 {
		wg.Add(1)
		go func() { defer wg.Done(); readUntilClosed(t, s, started) }()
	}
	for range 6 {
		<-started
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	_, err = s.Events(t.Context(), t0, t0.Add(time.Hour), "", 5)
	mustErrCode(t, err, store.ErrUnavailable, "closed")
}

// readUntilClosed pages events until the store answers closed; it signals after its first page.
func readUntilClosed(t *testing.T, s *Store, started chan<- struct{}) {
	for i := 0; ; i++ {
		_, err := s.Events(context.Background(), t0, t0.Add(time.Hour), "", store.MaxPage)
		if i == 0 {
			started <- struct{}{}
		}
		if err != nil {
			mustErrCode(t, err, store.ErrUnavailable, "closed")
			return
		}
	}
}

// M1: side files beside an empty main file are kept as <name>.orphan.<UTC>, byte-identical.
func TestOrphanSideFilesKept(t *testing.T) {
	for _, main := range []string{"absent", "empty"} {
		t.Run(main, func(t *testing.T) { orphansKept(t, main == "empty") })
	}
}

func orphansKept(t *testing.T, emptyMain bool) {
	b := newBed(t)
	live := filepath.Join(b.dir, LiveName)
	if emptyMain {
		if err := os.WriteFile(live, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	junk := []byte(strings.Repeat("stale side file ", 512))
	for _, suf := range []string{"-wal", "-journal"} {
		if err := os.WriteFile(live+suf, junk, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b.open(t)
	for _, suf := range []string{"-wal", "-journal"} {
		got, err := os.ReadFile(live + suf + ".orphan." + t0.Format("20060102T150405Z")) // #nosec G304 -- the test's own folder
		if err != nil || string(got) != string(junk) {
			t.Errorf("%s not kept as orphan: %v", suf, err)
		}
	}
}

// The cap of one transaction: 1,000 rows. Three queued requests of 600 rows commit in two
// transactions.
func TestTransactionRowCap(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	queued := queueBehindLock(t, b, s, 3, func(i int) func(*wtx) error {
		return func(w *wtx) error { return nil }
	}, 600)
	if n := s.health.commits.Load() - queued; n != 2 {
		t.Errorf("%d transactions, want 2", n)
	}
}

// The time budget of one transaction: 250 ms of Mono. A request that takes 300 ms ends the
// transaction; the next request commits in another.
func TestTransactionTimeBudget(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	queued := queueBehindLock(t, b, s, 2, func(i int) func(*wtx) error {
		return func(w *wtx) error {
			if i == 0 {
				b.clk.Advance(300 * time.Millisecond)
			}
			return nil
		}
	}, 1)
	if n := s.health.commits.Load() - queued; n != 2 {
		t.Errorf("%d transactions, want 2", n)
	}
}

// queueBehindLock holds the write lock from another connection until n requests of the given
// rows wait on the writer, then releases it and waits for all; it gives the commit count
// before the release. The blocking request's transaction takes queued requests as its budget
// allows, so the count after it is the number of transactions the n requests took part in.
func queueBehindLock(t *testing.T, b *bed, s *Store, n int, fn func(int) func(*wtx) error, rows int) int64 {
	t.Helper()
	c := b.raw(t)
	if err := c.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	// the first request sits in BEGIN IMMEDIATE (busy wait); the others wait on the queue
	block := make(chan error, 1)
	go func() { block <- s.write(t.Context(), 1, func(*wtx) error { return nil }) }()
	waitFor(t, func() bool { return len(s.reqs) == 0 })
	errs := make(chan error, n)
	for i := range n {
		go func() { errs <- s.write(t.Context(), rows, fn(i)) }()
		waitFor(t, func() bool { return len(s.reqs) == i+1 })
	}
	before := s.health.commits.Load()
	if err := c.Exec("COMMIT"); err != nil {
		t.Fatal(err)
	}
	if err := <-block; err != nil {
		t.Fatal(err)
	}
	for range n {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	return before // the blocking request's transaction takes the first queued ones
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 50_000_000 && !cond(); i++ {
		runtime.Gosched() // no clock: the writer waits in the driver's busy handler
	}
	if !cond() {
		t.Fatal("condition not reached")
	}
}

// A full queue answers ErrUnavailable (queue_full) at once.
func TestQueueFull(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	c := b.raw(t)
	if err := c.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.write(t.Context(), 1, func(*wtx) error { return nil }) }()
	waitFor(t, func() bool { return len(s.reqs) == 0 })
	for range WriterQueue {
		go func() { _ = s.write(t.Context(), 1, func(*wtx) error { return nil }) }()
	}
	waitFor(t, func() bool { return len(s.reqs) == WriterQueue })
	err := s.write(t.Context(), 1, func(*wtx) error { return nil })
	mustErrCode(t, err, store.ErrUnavailable, "queue_full")
	if err := c.Exec("COMMIT"); err != nil {
		t.Fatal(err)
	}
}

// quick_check at open: a damaged file is refused with check_failed and left as it is.
func TestDamagedFileRefused(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	for i := range 2000 {
		if _, err := s.AddEvent(t.Context(), store.Event{TS: t0.Add(time.Duration(i)), Severity: "info", Source: "db", Kind: "x",
			Detail: store.Some(strings.Repeat("d", 200))}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(b.dir, LiveName)
	data, err := os.ReadFile(live) // #nosec G304 -- the test's own folder
	if err != nil || len(data) < 40*PageSize {
		t.Fatalf("file %d bytes %v", len(data), err)
	}
	for i := 20 * PageSize; i < 21*PageSize; i++ {
		data[i] = 0x5a
	}
	if err := os.WriteFile(live, data, 0o600); err != nil { // #nosec G703 -- the test's own folder
		t.Fatal(err)
	}
	_, err = Open(b.opts())
	mustErrCode(t, err, store.ErrRefused, "check_failed")
}

// Pooled readers are opened read-only, not only query_only.
func TestReadersReadOnly(t *testing.T) {
	s := newBed(t).open(t)
	for _, r := range s.readers {
		if ro, bad := r.s.c.ReadOnly("main"); bad || !ro {
			t.Errorf("reader not opened read-only")
		}
	}
	if ro, _ := s.w.c.ReadOnly("main"); ro {
		t.Error("writer read-only")
	}
}

// A trigger planted in the file never fires (triggers off on every connection).
func TestPlantedTriggerDoesNotFire(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	_ = s.Close()
	c := b.raw(t)
	if err := c.Exec("CREATE TRIGGER evil AFTER INSERT ON event BEGIN INSERT INTO kv(k,v,ts) VALUES('pwned','1',0); END"); err != nil {
		t.Fatal(err)
	}
	s = b.open(t)
	_, _ = s.AddEvent(t.Context(), store.Event{TS: t0, Severity: "info", Source: "db", Kind: "x"})
	if v := queryText(t, c, "SELECT count(*) FROM kv WHERE k = 'pwned'"); v != "0" {
		t.Error("trigger fired")
	}
}

// RetireTarget of an unknown id is ErrInvalid (id), as SetTargetEnabled.
func TestRetireUnknownTarget(t *testing.T) {
	s := newBed(t).open(t)
	if err := s.RetireTarget(t.Context(), 999); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("%v", err)
	}
}

// A side file with a second link is refused at open.
func TestSideFileHardLinkRefused(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	_ = s.Close()
	other := filepath.Join(filepath.Dir(b.dir), "shm")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	shm := filepath.Join(b.dir, LiveName+"-shm")
	_ = os.Remove(shm)
	if err := os.Link(other, shm); err != nil {
		t.Fatal(err)
	}
	_, err := Open(b.opts())
	mustErrCode(t, err, store.ErrRefused, "io_error")
}
