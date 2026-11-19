// Package timing holds the helpers around the clock that no contract pins (brief C-05 3.3 and
// 5.1): a Stopwatch, the choice of a stored duration and its source, closing a connection when a
// context ends, and the record time form (UTC milliseconds, RFC 3339 with Z). It reads time only
// through the clock.Clock it is given and makes no real-clock call of its own.
package timing

import (
	"context"
	"io"
	"time"

	"nmb/internal/clock"
)

// Stopwatch measures an in-process duration on a Clock's Mono (F-04b 3.3 point 1, source mono).
type Stopwatch struct {
	c     clock.Clock
	start clock.Mono
}

// Start starts a Stopwatch on c now.
func Start(c clock.Clock) Stopwatch { return Stopwatch{c: c, start: c.Mono()} }

// Elapsed is the monotonic time since Start; 0 for a Stopwatch that was never started.
func (s Stopwatch) Elapsed() time.Duration {
	if s.c == nil {
		return 0
	}
	return s.c.Mono().Sub(s.start)
}

// Ms is Elapsed in whole milliseconds (integer division, no float).
func (s Stopwatch) Ms() int64 { return s.Elapsed().Milliseconds() }

// Begin is the Mono at Start, for a Span.
func (s Stopwatch) Begin() clock.Mono { return s.start }

// CloseOnDone closes c when ctx ends, so that a blocked Read or Write of a plain net.Conn returns
// (F-04d 4.9.5 Rules: socket I/O is bounded by the clock's context, never by SetDeadline with the
// wall clock). stop unregisters it and reports whether it had not run yet.
func CloseOnDone(ctx context.Context, c io.Closer) (stop func() bool) {
	return context.AfterFunc(ctx, func() { _ = c.Close() })
}
