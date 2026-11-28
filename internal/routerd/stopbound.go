package routerd

import (
	"time"

	"nmb/internal/clock"
)

// left is d, or what is left until the instant until when that is less (never below zero).
func (dm *daemon) left(until clock.Mono, d time.Duration) time.Duration {
	return min(d, max(until.Sub(dm.clock.Mono()), 0))
}

// cutShort notes the first part of the stop that did not end within its share (a code of the
// stop line: probe, recorder, speed_store).
func (dm *daemon) cutShort(part string) {
	if dm.stopCut == "" {
		dm.stopCut = part
	}
}

// bounded runs fn on a goroutine of its own and waits for it on the daemon's clock, at most d;
// false when it did not end in time (it then goes on alone until the process exits).
func (dm *daemon) bounded(fn func(), d time.Duration) bool {
	done := make(chan struct{})
	spawn(func() {
		defer close(done)
		fn()
	}, func() {})
	return dm.waitFor(done, d)
}
