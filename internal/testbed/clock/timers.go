package clock

import (
	"context"
	"sync"
	"time"

	nmbclock "nmb/internal/clock"
)

// fakeTimer is a Timer on a FakeClock.
type fakeTimer struct {
	c  *FakeClock
	ch chan time.Time
	e  *entry
}

// NewTimer returns a timer that fires once, d after now on this clock.
func (c *FakeClock) NewTimer(d time.Duration) nmbclock.Timer {
	t := &fakeTimer{c: c, ch: make(chan time.Time, 1)}
	t.e = &entry{fire: func(wall time.Time) { offer(t.ch, wall) }}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.addLocked(t.e, d)
	return t
}

// offer sends without blocking: a value the reader has not taken makes the new one drop.
func offer(ch chan time.Time, wall time.Time) {
	select {
	case ch <- wall:
	default:
	}
}

// drain drops a value the reader has not taken, so none of an old schedule is received.
func drain(ch chan time.Time) {
	select {
	case <-ch:
	default:
	}
}

func (t *fakeTimer) C() <-chan time.Time { return t.ch }

// Stop reports whether it stopped the timer before it fired; a value not yet received is dropped.
func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := t.c.removeLocked(t.e)
	drain(t.ch)
	return was
}

// Reset reschedules the timer d from now and reports whether it was still pending.
func (t *fakeTimer) Reset(d time.Duration) bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := t.c.removeLocked(t.e)
	drain(t.ch)
	t.c.addLocked(t.e, d)
	return was
}

// fakeTicker is a Ticker on a FakeClock.
type fakeTicker struct {
	c  *FakeClock
	ch chan time.Time
	e  *entry
}

// NewTicker returns a ticker with period d. A d of zero or less panics, as time.NewTicker does.
func (c *FakeClock) NewTicker(d time.Duration) nmbclock.Ticker {
	if d <= 0 {
		panic("clock: NewTicker with a non-positive period")
	}
	t := &fakeTicker{c: c, ch: make(chan time.Time, 1)}
	t.e = &entry{period: int64(d), fire: func(wall time.Time) { offer(t.ch, wall) },
		unread: func() bool { return len(t.ch) > 0 }}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.addLocked(t.e, d)
	return t
}

func (t *fakeTicker) C() <-chan time.Time { return t.ch }

// Stop ends the ticker; a tick not yet received is dropped.
func (t *fakeTicker) Stop() {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	t.c.removeLocked(t.e)
	drain(t.ch)
}

// Reset changes the period and starts it from now; a tick of the old schedule not yet received
// is dropped. A d of zero or less panics.
func (t *fakeTicker) Reset(d time.Duration) {
	if d <= 0 {
		panic("clock: Ticker.Reset with a non-positive period")
	}
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	t.c.removeLocked(t.e)
	drain(t.ch)
	t.e.period = int64(d)
	t.c.addLocked(t.e, d)
}

// AfterFunc runs f on its own goroutine when the clock reaches d from now. stop reports whether
// it stopped the call before it ran.
func (c *FakeClock) AfterFunc(d time.Duration, f func()) (stop func() bool) {
	e := &entry{fire: func(time.Time) { go f() }}
	c.mu.Lock()
	c.addLocked(e, d)
	c.mu.Unlock()
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.removeLocked(e)
	}
}

// Sleep waits until the clock has advanced by d or ctx is done; then it returns ctx.Err().
func (c *FakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ch := make(chan struct{}, 1)
	e := &entry{fire: func(time.Time) { ch <- struct{}{} }}
	c.mu.Lock()
	c.addLocked(e, d)
	c.waiters++
	c.notifyLocked()
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.waiters--
		c.removeLocked(e)
		c.notifyLocked()
		c.mu.Unlock()
	}()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WithTimeout returns a context that is done when the clock has advanced by d, with
// context.DeadlineExceeded, or when parent is done. Its own deadline is not reported (Deadline
// answers the parent's, if any), so a fake deadline never becomes a kernel socket deadline
// (F-04d 4.9.5), while a real deadline of the parent (tier.RealDeadline) still does.
func (c *FakeClock) WithTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.withTimeoutLocked(parent, d)
}

// WithDeadline is WithTimeout until the instant m of this clock (F-04d 4.9.5). For a zero Mono,
// a Mono of another source, or one already reached, the context is done at once with
// context.DeadlineExceeded (O-F04-434: the deadline cannot be honoured, so it counts as passed;
// the caller never waits without a bound). Zero and foreign Monos are counted in BadDeadlines.
func (c *FakeClock) WithDeadline(parent context.Context, m nmbclock.Mono) (context.Context, context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.monoLocked()
	if foreign(m, now) {
		c.badDeadlines++
	}
	return c.withTimeoutLocked(parent, m.Sub(now))
}

// foreign reports a Mono that is zero or comes from another source than now's: its Sub is 0
// and, unlike an equal Mono of the same source, a nanosecond later is not after now.
func foreign(m, now nmbclock.Mono) bool {
	return m.IsZero() || (m.Sub(now) == 0 && !m.Add(time.Nanosecond).After(now))
}

func (c *FakeClock) withTimeoutLocked(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	fc := &fakeCtx{Context: parent, done: make(chan struct{})}
	e := &entry{fire: func(time.Time) { fc.finish(context.DeadlineExceeded) }}
	c.addLocked(e, d)
	stopParent := context.AfterFunc(parent, func() { fc.finish(parent.Err()) })
	cancel := func() {
		fc.finish(context.Canceled)
		stopParent()
		c.mu.Lock()
		c.removeLocked(e)
		c.mu.Unlock()
	}
	return fc, cancel
}

// BadDeadlines counts WithDeadline calls with a zero Mono or a Mono of another source: a
// programming error the fake reports here, so a test can assert that none happened.
func (c *FakeClock) BadDeadlines() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.badDeadlines
}

// fakeCtx is a context driven by a FakeClock.
type fakeCtx struct {
	context.Context
	once sync.Once
	mu   sync.Mutex
	err  error
	done chan struct{}
}

func (f *fakeCtx) finish(err error) {
	f.once.Do(func() {
		f.mu.Lock()
		f.err = err
		f.mu.Unlock()
		close(f.done)
	})
}

// Deadline is the parent's deadline: the fake one exists only on the fake clock.
func (f *fakeCtx) Deadline() (time.Time, bool) { return f.Context.Deadline() }

func (f *fakeCtx) Done() <-chan struct{} { return f.done }

func (f *fakeCtx) Err() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}
