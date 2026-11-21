// Package kernrand fills a buffer with the kernel's random bytes through getrandom(2), issued
// directly (package RT-1043b2a). It stands in for crypto/rand in internal/statefile: since the
// toolchain's FIPS 140 module, crypto/rand links crypto/internal/fips140/drbg, whose 32 MiB
// zero-filled array made the router's nmbd a program with a 33 MB writable segment, which the
// kernel of the 32 MiB board (vm.overcommit_memory=0) refused to start
// (docs/briefs/RT-1043b2a-notes.md).
//
// There is one source and no other: no random device file, no clock, no generator of the
// runtime. A kernel without the call, a refused call, an answer that cannot be right: each is an
// error and the caller writes nothing (fail closed). The call itself (getrandom_linux.go) is the
// package's only use of unsafe: getrandom takes a pointer to the buffer, and Go's frozen syscall
// package has no wrapper for it.
package kernrand

import (
	"errors"
	"fmt"
	"syscall"
)

// flagsBlocking is getrandom's flags argument 0: the urandom pool, and the call waits until the
// kernel has seeded it once (never GRND_NONBLOCK = 1, never GRND_INSECURE = 4). The router's
// seccomp filter allows getrandom with exactly this value (internal/sandbox), and
// TestFillAsksWithFlagsZero pins it.
const flagsBlocking uintptr = 0

// errBadCount: the kernel's answer was no bytes, or more than were asked for.
var errBadCount = errors.New("kernrand: getrandom answered an impossible byte count")

// Read fills p with random bytes of the kernel, all of p or an error. With an error the content
// of p is not random and must not be used.
func Read(p []byte) error { return fill(p, getrandom) }

// kernelCall is one getrandom(p, len(p), flags) of the kernel.
type kernelCall func(p []byte, flags uintptr) (int, syscall.Errno)

// fill calls read with flagsBlocking until p is full. An interrupted call (EINTR, possible while the kernel's
// pool is not seeded yet) is repeated, a short answer is continued; every other error, and an
// answer of zero or of more bytes than asked, ends it.
func fill(p []byte, read kernelCall) error {
	for len(p) > 0 {
		n, errno := read(p, flagsBlocking)
		switch {
		case errno == syscall.EINTR:
			continue
		case errno != 0:
			return fmt.Errorf("kernrand: getrandom: %w", errno)
		case n <= 0 || n > len(p):
			return errBadCount
		}
		p = p[n:]
	}
	return nil
}
