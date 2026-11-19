package clock

import (
	"context"
	"os"
	"sync"
	"time"
)

// bootPrefixLen is the length of the boot id part of a BootStamp (F-04d 4.9.5: 8 hex digits).
const bootPrefixLen = 8

// badMono is the cause of a WithDeadline context on a Mono that cannot be honoured (a zero Mono
// or one of another source, O-F04-434). It wraps context.DeadlineExceeded and is not exported:
// the pinned shape (F-04d 4.16) has no name for it; callers read context.Cause.
type badMono struct{}

func (badMono) Error() string {
	return "clock: WithDeadline on a zero Mono or a Mono of another source: " + context.DeadlineExceeded.Error()
}

func (badMono) Unwrap() error { return context.DeadlineExceeded }

// realClock is the one real Clock of a process (F-04d 4.9.5, brief C-05 3.3). Its Mono readings
// are the runtime's monotonic clock measured from start, the instant taken at New.
type realClock struct {
	o      *origin
	start  time.Time // carries Go's monotonic reading
	boot   BootSource
	bootID string // the first 8 hex digits of the boot id, read once at New; "" when unknown
	zones  ZoneSource
	loader zoneLoader

	mu    sync.Mutex
	cache zoneCache
}

// New returns the real clock built on the given boot and zone sources (F-04d 4.16). It never
// fails: a nil BootSource knows nothing (Boot gives false), a nil ZoneSource has no database and
// no zone (Location is UTC and false, ZoneInfo the zero ZoneFacts).
func New(src BootSource, zones ZoneSource) Clock {
	c := &realClock{o: &origin{}, start: time.Now(), boot: src, zones: zones,
		loader: zoneLoader{openRoot: os.OpenRoot}}
	if src != nil {
		if id, ok := src.BootID(); ok {
			c.bootID = bootPrefix(id)
		}
	}
	return c
}

// bootPrefix gives the first 8 digits of a boot id when they are lower-case hex, else "".
func bootPrefix(id string) string {
	if len(id) < bootPrefixLen {
		return ""
	}
	p := id[:bootPrefixLen]
	for i := 0; i < len(p); i++ {
		if !(p[i] >= '0' && p[i] <= '9' || p[i] >= 'a' && p[i] <= 'f') {
			return ""
		}
	}
	return p
}

func (c *realClock) Mono() Mono { return Mono{src: c.o, ns: int64(time.Since(c.start))} }

func (c *realClock) Wall() time.Time { return time.Now().UTC() }

func (c *realClock) Boot() (BootStamp, bool) {
	if c.boot == nil || c.bootID == "" {
		return BootStamp{}, false
	}
	d, ok := c.boot.Boottime()
	if !ok || d < 0 {
		return BootStamp{}, false
	}
	return BootStamp{Boot: c.bootID, Ms: d.Milliseconds()}, true
}

func (c *realClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *realClock) AfterFunc(d time.Duration, f func()) func() bool {
	return time.AfterFunc(d, f).Stop
}

func (c *realClock) WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return c.WithDeadline(ctx, c.Mono().Add(d))
}

// WithDeadline gives a context with a real deadline: start plus the Mono's offset, a time.Time
// that keeps the monotonic reading, so ctx.Deadline() is right for the kernel's socket deadlines.
// A zero or foreign Mono is done at once with the cause badMono (O-F04-434, fail closed).
func (c *realClock) WithDeadline(ctx context.Context, m Mono) (context.Context, context.CancelFunc) {
	if m.src != c.o {
		return context.WithDeadlineCause(ctx, c.start, badMono{})
	}
	return context.WithDeadline(ctx, c.start.Add(time.Duration(m.ns)))
}
