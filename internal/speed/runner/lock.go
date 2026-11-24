package runner

import (
	"context"
	"errors"
	"sync"
	"time"

	"nmb/internal/clock"
)

// The lock's bounds (M-04 3.1 point 2): a person's job waits at most personWait, and at most
// maxWaiters jobs wait; one more is refused.
const (
	personWait = 600 * time.Second
	maxWaiters = 4
)

// errQueueFull is the refusal of a job past maxWaiters.
var errQueueFull = errors.New("runner: the queue is full")

// lock is the box's one measurement lock (M-04 3.1, brief M-04a R5, D13). Waiters are served in
// the order they came (FIFO); holding it is never needed to read whether it is held (NF-M04-4).
type lock struct {
	mu      sync.Mutex
	held    int64 // the holding job's id; 0: free
	waiting []*waiter
}

// waiter is one job in the queue; ready is closed when the lock is handed to it.
type waiter struct {
	job   int64
	ready chan struct{}
}

// tryAcquire takes the lock for job when it is free and nobody waits.
func (l *lock) tryAcquire(job int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held != 0 || len(l.waiting) > 0 {
		return false
	}
	l.held = job
	return true
}

// enqueue takes the lock at once or a place in the queue (the job is accepted only then:
// KF-0387). It returns the waiter when the job must wait.
func (l *lock) enqueue(job int64) (*waiter, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held == 0 && len(l.waiting) == 0 {
		l.held = job
		return nil, nil
	}
	if len(l.waiting) >= maxWaiters {
		return nil, errQueueFull
	}
	w := &waiter{job: job, ready: make(chan struct{})}
	l.waiting = append(l.waiting, w)
	return w, nil
}

// wait waits for the lock to be handed to w, at most personWait on clk or until ctx ends. On
// false the waiter has left the queue (or the lock was handed to it just then and is released
// again).
func (l *lock) wait(ctx context.Context, clk clock.Clock, w *waiter) bool {
	t := clk.NewTimer(personWait)
	defer t.Stop()
	select {
	case <-w.ready:
		return true
	case <-t.C():
	case <-ctx.Done():
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, o := range l.waiting {
		if o == w {
			l.waiting = append(l.waiting[:i], l.waiting[i+1:]...)
			return false
		}
	}
	// Handed over between the select and the lock: give it on.
	l.releaseLocked(w.job)
	return false
}

// release gives the lock to the first waiter, or frees it.
func (l *lock) release(job int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.releaseLocked(job)
}

func (l *lock) releaseLocked(job int64) {
	if l.held != job {
		return
	}
	l.held = 0
	if len(l.waiting) > 0 {
		w := l.waiting[0]
		l.waiting = l.waiting[1:]
		l.held = w.job
		close(w.ready)
	}
}

// state is the holder (0: free) and how many wait.
func (l *lock) state() (int64, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held, len(l.waiting)
}
