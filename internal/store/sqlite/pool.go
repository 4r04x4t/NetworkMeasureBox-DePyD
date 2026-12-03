package sqlite

import (
	"context"

	"nmb/internal/store"
)

// reader is one read-only connection of the pool with its statement cache.
type reader struct{ s *stmts }

// read runs fn in one short read transaction on a pooled connection, which is returned before
// the page leaves the store (F-04b 3.14; KF-0111).
func (s *Store) read(ctx context.Context, fn func(*stmts) error) error {
	var r *reader
	select {
	case r = <-s.pool:
	case <-s.done:
		return store.Unavailable("closed", nil)
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { s.pool <- r }()
	if s.isClosed() {
		return store.Unavailable("closed", nil)
	}
	if _, err := r.s.exec("BEGIN"); err != nil {
		return store.Unavailable("busy", err)
	}
	err := fn(r.s)
	if _, cerr := r.s.exec("COMMIT"); cerr != nil {
		_, _ = r.s.exec("ROLLBACK")
		if err == nil {
			err = store.Unavailable("io_error", cerr)
		}
	}
	return typed(err)
}

func (s *Store) isClosed() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closed
}

// checkLimit refuses a page limit outside 1..MaxPage (brief 2.14).
func checkLimit(limit int) error {
	if limit < 1 || limit > store.MaxPage {
		return store.Invalid("limit")
	}
	return nil
}
