package clock

import (
	"fmt"
	"time"
)

// DefaultWaitLimit bounds the real-time waits of BlockUntil* when the limit given is zero.
const DefaultWaitLimit = 5 * time.Second

// BlockUntilWaiters waits until at least n goroutines are blocked in Sleep on this clock, so a
// test does not advance before a goroutine has reached its Sleep. This is the test bed's only
// real-time wait (an allowed place of hermeticcheck), bounded by limit (0: DefaultWaitLimit).
func (c *FakeClock) BlockUntilWaiters(n int, limit time.Duration) error {
	return c.blockUntil(limit, fmt.Sprintf("%d goroutines in Sleep", n), func() bool { return c.waiters >= n })
}

// BlockUntilPending waits until at least n timers, tickers, AfterFuncs, sleeps or deadlines are
// scheduled, bounded by limit like BlockUntilWaiters.
func (c *FakeClock) BlockUntilPending(n int, limit time.Duration) error {
	return c.blockUntil(limit, fmt.Sprintf("%d scheduled timers", n), func() bool { return len(c.timers) >= n })
}

func (c *FakeClock) blockUntil(limit time.Duration, what string, cond func() bool) error {
	if limit <= 0 {
		limit = DefaultWaitLimit
	}
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		ok, changed := cond(), c.changed
		c.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-changed:
		case <-deadline.C:
			return fmt.Errorf("clock: not %s after %v of real time", what, limit)
		}
	}
}
