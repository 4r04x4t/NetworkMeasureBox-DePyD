package netns

import (
	"testing"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/nl"
)

func TestMain(m *testing.M) { host.Main(m) }

// The bed may import nl, and read CLOCK_MONOTONIC with unix.ClockGettime (a single allowed name);
// the rest of the rule holds.
func TestClockNames(t *testing.T) {
	var ts unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts)
	_ = unix.Nanosleep(&ts, nil) // want:realclock
	_ = nl.Dial
}
