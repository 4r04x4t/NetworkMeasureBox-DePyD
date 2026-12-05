package config

import (
	"context"
	"errors"
	"sync"
)

// takeLock takes nmb.conf's lock within LockWait (C01-R05), fairly: a saver first queues on
// the turnstile nmb.conf.queue, then waits for nmb.conf.lock blocking in the kernel, and lets
// the turnstile go once it holds the lock. A writer that releases the lock and wants it again
// must pass the turnstile, which the waiter holds, so it cannot take the lock back first
// (quality review: a polling waiter was starved). The wait ends early when ctx ends.
func (s *Store) takeLock(ctx context.Context) (*lockFile, error) {
	if s.abandoned.Load() > 0 {
		// an earlier wait timed out and its waiter still blocks in flock: refuse at once rather
		// than leave one more goroutine, thread and descriptor per save behind a hung holder
		return nil, errLockBusy
	}
	ctx, cancel := s.opts.Clock.WithTimeout(ctx, LockWait)
	defer cancel()
	turn, err := s.confDir.openLock(QueueName, lockMode, s.opts.UID, []uint32{s.opts.UID})
	if err != nil {
		return nil, err
	}
	if err := s.waitLock(ctx, turn); err != nil {
		return nil, err
	}
	defer turn.release()
	lock, err := s.confDir.openLock(LockName, lockMode, s.opts.UID, s.opts.LockOwners)
	if err != nil {
		return nil, err
	}
	if err := s.waitLock(ctx, lock); err != nil {
		return nil, err
	}
	return lock, nil
}

// waitLock takes l's flock, waiting in the kernel until ctx ends. On failure l is released (an
// abandoned wait lets the lock go the moment it would have been granted, and counts in
// s.abandoned until then, so at most one waiter is ever left behind).
func (s *Store) waitLock(ctx context.Context, l *lockFile) error {
	if err := l.tryLock(); !errors.Is(err, errLockBusy) {
		if err != nil {
			l.release()
		}
		return err
	}
	var mu sync.Mutex
	gaveUp := false
	got := make(chan error, 1)
	go func() { // the one goroutine of this wait: it lets a lock go that came too late
		err := l.lockWait()
		mu.Lock()
		defer mu.Unlock()
		if gaveUp {
			l.release()
			s.abandoned.Add(-1)
			return
		}
		got <- err
	}()
	select {
	case err := <-got:
		return s.granted(l, err)
	case <-ctx.Done():
		mu.Lock()
		defer mu.Unlock()
		select {
		case err := <-got: // granted while the wait ran out
			return s.granted(l, err)
		default:
		}
		gaveUp = true
		s.abandoned.Add(1)
		return ctx.Err()
	}
}

// granted is the end of a wait whose flock call returned: the lock, or a failure released.
func (s *Store) granted(l *lockFile, err error) error {
	if err != nil {
		l.release()
	}
	return err
}
