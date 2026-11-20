package routerd

import (
	"io"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
)

// stderrBound is how long one line to stderr is waited for. stderr is a pipe procd reads, like
// stdout (brief 3.2): while procd or logd stand still a write(2) to it blocks for as long as
// they do, and a daemon that waits there neither exits nor takes its stop signal (second
// check of RT-1043b1, finding 2). The lines to stderr are the last thing a run does (a
// refused start, the fixed panic line), so each is handed to a goroutine and waited for on
// the monotonic clock; after the bound the caller goes on to its exit and the line is lost.
// The worst case of an end is then flushBound for the last log line plus stderrBound for the
// stderr line: one second, inside StopBound. Nothing here needs a system call the blocking
// write did not need (no fcntl, no poll, no O_NONBLOCK).
const stderrBound = 500 * time.Millisecond

// say writes one line to stderr and reports whether it was written within stderrBound. It
// never waits longer, whatever the writer does; a writer that panics is "not written". c is
// the daemon's clock; nil, or one whose timer panics, is replaced by the machine's clock, so
// that a broken dependency cannot take the bound away.
func say(c clock.Clock, stderr io.Writer, line []byte) bool {
	if stderr == nil {
		return false
	}
	timer := boundTimer(c, stderrBound)
	defer timer.Stop()
	var ok atomic.Bool
	done := make(chan struct{})
	spawn(func() {
		defer close(done) // also when the writer panics: spawn recovers after this
		n, err := stderr.Write(line)
		ok.Store(err == nil && n == len(line))
	}, func() {})
	select {
	case <-done:
		return ok.Load()
	case <-timer.C():
		return false
	}
}

// boundTimer is a timer of the given clock, or of the machine's when there is none or it panics.
func boundTimer(c clock.Clock, d time.Duration) (t clock.Timer) {
	defer func() {
		if recover() != nil {
			t = clock.New(nil, nil).NewTimer(d)
		}
	}()
	if c == nil {
		c = clock.New(nil, nil)
	}
	return c.NewTimer(d)
}
