package tests

import (
	"testing"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/nl" // want:nlimport
)

// golang.org/x/sys/unix reaches the clock, the environment and execve as the standard library does.
func TestUnixNames(t *testing.T) {
	var ts unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts) // want:realclock
	_, _ = unix.Getenv("HOME")                       // want:getenv
	_ = unix.Exec("/bin/true", nil, nil)             // want:exec
	_ = nl.Dial
}
