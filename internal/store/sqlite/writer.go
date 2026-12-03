package sqlite

import (
	"context"
	"errors"
	"fmt"
	"time"

	"nmb/internal/store"
)

// wtx is what a write request sees: the writer's statements inside the open transaction and
// the wall time of the request's turn (UTC).
type wtx struct {
	s   *stmts
	now time.Time
}

// wreq is one write request on the writer's queue (brief 2.3, 4.2).
type wreq struct {
	rows int
	fn   func(*wtx) error
	done chan error
}

// write queues fn on the writer and waits for its own answer. A full queue is ErrUnavailable at
// once (brief 2.14); a closed store is ErrUnavailable. When ctx ends first the request may
// still commit; its answer is then dropped.
func (s *Store) write(ctx context.Context, rows int, fn func(*wtx) error) error {
	r := &wreq{rows: max(rows, 1), fn: fn, done: make(chan error, 1)}
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return store.Unavailable("closed", nil)
	}
	select {
	case s.reqs <- r:
		s.mu.RUnlock()
	default:
		s.mu.RUnlock()
		s.health.queueFull.Add(1)
		return store.Unavailable("queue_full", nil)
	}
	select {
	case err := <-r.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// run is the writer goroutine: it owns the read-write connection. Consecutive requests share
// one BEGIN IMMEDIATE transaction, each inside its own SAVEPOINT, so one bad request fails
// alone; a transaction holds the lock at most TxBudget or TxMaxRows (brief 2.3).
func (s *Store) run() {
	defer close(s.writerDone)
	for first := range s.reqs {
		s.group(first)
	}
}

func (s *Store) group(first *wreq) {
	batch := []*wreq{first}
	errs := []error{nil}
	if _, err := s.w.exec("BEGIN IMMEDIATE"); err != nil {
		first.done <- store.Unavailable("busy", err)
		return
	}
	start := s.clk.Mono()
	rows := 0
	for i := 0; ; i++ {
		errs[i] = s.one(batch[i])
		rows += batch[i].rows
		if rows >= TxMaxRows || s.clk.Mono().Sub(start) >= TxBudget {
			break
		}
		next, ok := s.tryNext()
		if !ok {
			break
		}
		batch = append(batch, next)
		errs = append(errs, nil)
	}
	if _, err := s.w.exec("COMMIT"); err != nil {
		_, _ = s.w.exec("ROLLBACK")
		for i := range errs {
			errs[i] = store.Unavailable("io_error", err)
		}
	} else {
		s.health.commits.Add(1)
	}
	for i, r := range batch {
		r.done <- errs[i]
	}
}

func (s *Store) tryNext() (*wreq, bool) {
	select {
	case r, ok := <-s.reqs:
		return r, ok
	default:
		return nil, false
	}
}

// one runs a request inside its savepoint; a failure rolls back that request only.
func (s *Store) one(r *wreq) error {
	if _, err := s.w.exec("SAVEPOINT r"); err != nil {
		return store.Unavailable("io_error", err)
	}
	err := r.fn(&wtx{s: s.w, now: s.clk.Wall().UTC()})
	if err != nil {
		_, _ = s.w.exec("ROLLBACK TO r")
		s.health.failedWrites.Add(1)
	}
	if _, rerr := s.w.exec("RELEASE r"); rerr != nil && err == nil {
		err = store.Unavailable("io_error", rerr)
	}
	return typed(err)
}

// typed keeps a typed store error and wraps any other (an engine error) as ErrUnavailable.
func typed(err error) error {
	var e *store.Error
	if err == nil || errors.As(err, &e) {
		return err
	}
	return store.Unavailable("io_error", fmt.Errorf("write: %w", err))
}
