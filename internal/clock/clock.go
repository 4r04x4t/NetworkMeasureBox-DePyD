// Package clock is the one clock contract of the box (F-04d 4.9.5 and 4.16 at 11f8cd9): the
// opaque in-process instant Mono, the cross-process BootStamp, the Clock interface with its
// timers, and the boot and zone sources a real clock is built from.
//
// Types-only part written by F-06a under O-F04-431/-454; C-05 (clock) and N-01/N-02 (platform)
// add the implementations without changing these declarations.
//
// There is no real clock here: no constructor of a Clock and no reading of the machine's clocks.
// C-05 adds clock.New(src BootSource, zones ZoneSource) and the real implementation. The test
// bed's FakeClock (nmb/internal/testbed/clock) implements Clock with a ManualSource.
package clock

import (
	"context"
	"time"
)

// Clock is the clock every component receives (F-04d 4.9.5, the operation table; 4.16, the Go
// shape). Product code reads time only through it.
type Clock interface {
	Mono() Mono
	Wall() time.Time
	Location() (*time.Location, bool)
	ZoneInfo() ZoneFacts
	Boot() (BootStamp, bool)
	NewTimer(time.Duration) Timer
	NewTicker(time.Duration) Ticker
	Sleep(context.Context, time.Duration) error
	AfterFunc(time.Duration, func()) func() bool
	WithTimeout(context.Context, time.Duration) (context.Context, context.CancelFunc)
	WithDeadline(context.Context, Mono) (context.Context, context.CancelFunc)
}

// Timer is a one-shot timer on a Clock's own monotonic time. F-04d 4.9.5 and 4.16 name it and
// leave its shape to F-06 with C-05 (O-F04-432): C delivers the wall time (UTC) of the firing;
// Stop and Reset report whether the timer was still pending; after either returns, no value of
// the earlier schedule is received (Go 1.23 timer semantics). A d of zero or less fires at once.
type Timer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(d time.Duration) bool
}

// Ticker is a periodic timer on a Clock's own monotonic time (F-04d 4.9.5: a ticker drops ticks
// a slow reader misses, no backlog; shape O-F04-432 as Timer). C keeps at most one tick. After
// Stop or Reset returns, no tick of the earlier schedule is received. A period of zero or less
// panics, as in the time package.
type Ticker interface {
	C() <-chan time.Time
	Stop()
	Reset(d time.Duration)
}

// BootSource is what a real clock reads its boot facts from (F-04d 4.16: the subset of System;
// false when unknown).
type BootSource interface {
	Boottime() (time.Duration, bool)
	BootID() (string, bool)
}

// ZoneSource gives a real clock the zone database and the current zone name (F-04d 4.9.5, "How
// Location() gets its zone"; 4.16).
type ZoneSource interface {
	ZoneDatabase() ZoneDB
	Zone() (name string, ok bool)
}

// ZoneDB is the one shape of ZoneDatabase() (F-04d 4.9.1 and 4.9.5; 4.16).
type ZoneDB struct {
	Present bool
	Path    string
	Version string /* tz_version or "" */
	Kind    string /* "tzif", "posix_tz" or "" */
}

// ZoneFacts is the read-only zone fact of a Clock: the database and the current zone (F-04d
// 4.9.5; 4.16).
type ZoneFacts struct {
	Database  ZoneDB
	Zone      string
	ZoneKnown bool
}
