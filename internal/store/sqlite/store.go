// Package sqlite is the store of F-04b 3.14 on SQLite (brief C-02, 4.1): the only importer of
// the driver and the only package that issues SQL. One writer goroutine owns the read-write
// connection; a fixed pool of read-only connections serves list calls one page each.
package sqlite

import (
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
}

// Store is an open live database.
type Store struct {
	clk  clock.Clock
	dir  *os.File
	path string
	prof Profile

	w          *stmts
	reqs       chan *wreq
	writerDone chan struct{}
	pool       chan *reader
	readers    []*reader

	mu     sync.RWMutex
	closed bool
	done   chan struct{} // closed by Close: reads waiting for a connection give up

	health counters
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

// Close stops accepting requests (ErrUnavailable), lets the writer finish the queue, closes
// every connection and releases the folder lock. The final snapshot is C-02b's.
func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.reqs)
	close(s.done)
	s.mu.Unlock()
	<-s.writerDone
	var first error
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
	if err := s.dir.Close(); err != nil && first == nil {
		first = err
	}
	return first
}
