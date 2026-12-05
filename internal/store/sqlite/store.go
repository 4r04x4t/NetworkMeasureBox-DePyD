// Package sqlite is the store of F-04b 3.14 on SQLite (brief C-02, 4.1): the only importer of
// the driver and the only package that issues SQL. One writer goroutine owns the read-write
// connection; a fixed pool of read-only connections serves list calls one page each.
package sqlite

import (
	"context"
	"crypto/rand"
	"io"
	"os"
	"sync"
	"sync/atomic"

	"nmb/internal/clock"
	"nmb/internal/store"
)

// Options are the dependencies of Open. Dir is the database folder RUN/db from Layout(); no
// other path is opened and no environment variable chooses one (brief 2.1).
type Options struct {
	Dir     string
	Profile Profile
	Clock   clock.Clock
	// Version is the build's version text of spec/version/text.md; unset = unknown (written
	// as NULL in schema_history, never a placeholder word).
	Version store.Opt[string]
	// Rand gives the bytes of db_id; nil = crypto/rand.
	Rand io.Reader
	// PersistDir is PERSIST/db of Layout(): the persistent copy's folder (brief 2.1). Unset =
	// no persistent copy (no restore, no snapshot); the general build always sets it.
	PersistDir string
	// Mode is live (default), verify or readonly (brief 2.16); only the caller chooses it.
	Mode Mode
	// Synced reports whether the wall clock is synchronised (ClockSync().synced, F-04d 4.9.1);
	// nil = unknown, so retention deletes nothing by age.
	Synced func() bool
	// LiveLayout is the box's own RUN/db and PERSIST/db, compared in mode verify only.
	LiveLayout [2]string
	// Owner is the owner's storage settings (package SETWEB), asked at every prune; nil: the
	// spec's retention only.
	Owner func() OwnerRetention
}

// Mode is the open mode of F-04b 3.14 lifecycle.
type Mode int

// The modes of brief 2.16.
const (
	ModeLive Mode = iota
	ModeVerify
	ModeReadonly
)

// Store is an open live database.
type Store struct {
	clk  clock.Clock
	dir  *os.File
	path string
	prof Profile
	own  func() OwnerRetention

	w          *stmts
	reqs       chan *wreq
	writerDone chan struct{}
	pool       chan *reader
	readers    []*reader

	mu     sync.RWMutex
	closed bool
	done   chan struct{} // closed by Close: reads waiting for a connection give up

	health counters

	mode     Mode
	readOnly bool
	closing  bool
	pdir     *os.File // PERSIST/db, nil without a persistent copy
	life     lifeState
	maint    *maintainer
	roll     *rollupState
	prune    *pruneState
	snapMu   chan struct{}
	// afterStep runs between two backup steps of a snapshot (a test hook; nil = none).
	afterStepHook func()
	stepPagesTest int // a test sets fewer pages per backup step
}

func (s *Store) afterStep() {
	if s.afterStepHook != nil {
		s.afterStepHook()
	}
}

// counters are the store's own counts for its status (brief 2.13); atomic, so aligned on
// 32-bit ARM and MIPS.
type counters struct {
	queueFull    atomic.Int64
	failedWrites atomic.Int64
	duplicates   atomic.Int64
	commits      atomic.Int64
}

func randReader(r io.Reader) io.Reader {
	if r == nil {
		return rand.Reader
	}
	return r
}

// Close stops accepting requests (ErrUnavailable), lets the writer finish the queue, rolls up
// the settled minutes, takes the final snapshot after every write (C02-R05), closes every
// connection and releases the folder lock (brief 4.2).
func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed || s.closing {
		s.mu.Unlock()
		return nil
	}
	s.closing = true
	s.mu.Unlock()
	if s.readOnly {
		return s.closeReadonly()
	}
	if s.maint != nil {
		close(s.maint.stop)
		<-s.maint.done
	}
	ctx := context.Background()
	_, _ = s.Rollup(ctx, s.clk.Wall())
	s.mu.Lock()
	s.closed = true
	close(s.reqs)
	s.mu.Unlock()
	<-s.writerDone
	var first error
	if s.pdir != nil && s.mode == ModeLive {
		first = s.snapshot(ctx)
	}
	s.mu.Lock()
	close(s.done)
	s.mu.Unlock()
	// every reader is taken back from the pool before it is closed: a read in flight ends
	// first and returns its connection (B1 of the C-02a verification)
	for range s.readers {
		r := <-s.pool
		c := r.s.c
		r.s.close()
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	wc := s.w.c
	s.w.close()
	if err := wc.Close(); err != nil && first == nil {
		first = err
	}
	if s.pdir != nil {
		_ = s.pdir.Close()
	}
	if err := s.dir.Close(); err != nil && first == nil {
		first = err
	}
	return first
}
