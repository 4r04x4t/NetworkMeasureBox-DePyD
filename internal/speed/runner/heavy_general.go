//go:build !router

package runner

import "sync/atomic"

// The heavy-job lock beside the speed tests (package OPENS-1 item 3; brief M-13 B-1): OONI's runs
// load the line like a speed test, so a scheduled speed test is held as busy while one runs, and
// OONI's schedule asks Busy before it starts one. A person's speed test is never held by it.

// heavyGate is another heavy job's "running" (nil: none).
type heavyGate struct {
	running atomic.Pointer[func() bool]
}

// SetHeavy gives the schedule another heavy job's state; running is called from the schedule's
// goroutine and must not block.
func (r *Runner) SetHeavy(running func() bool) {
	if running != nil {
		r.gen.heavy.running.Store(&running)
	}
}

// heavyBusy: another heavy job runs now.
func (r *Runner) heavyBusy() bool {
	f := r.gen.heavy.running.Load()
	return f != nil && (*f)()
}

// Busy reports whether a speed test runs or waits for the measurement lock.
func (r *Runner) Busy() bool {
	held, waiting := r.lock.state()
	return held != 0 || waiting > 0
}
