package routerd

import (
	"nmb/internal/clock"
	"nmb/internal/clock/bootfile"
)

// The boot source of the router build (brief RT-1043b section 4, B-R20; F-04d 4.9.1). It stands
// in for the platform's System (owner N-17/P-10; brief 13, B-4) and is replaced, not extended,
// when that lands.
//
//	BootID    the kernel's boot id file, a random UUID made once per boot
//	Boottime  the first field of the kernel's uptime file: seconds since boot with two decimals,
//	          the kernel's CLOCK_BOOTTIME (it goes on while the machine sleeps)
//
// The brief names clock_gettime(CLOCK_BOOTTIME) "through the syscall package". Go's syscall
// package has no such function for Linux, and the raw call needs a pointer made with unsafe,
// which no file of this package may import since the second check of RT-1043b1 (unsafe could
// forge the proof of the seccomp filter). The uptime file gives the same clock in steps of
// 10 ms through open, read and close, which the filter allows already: no new system call,
// no unsafe. Both ends of the status path (the daemon and "nmbd --status") read it the same
// way, so their stamps compare.
//
// Unknown stays unknown: a file that is missing, unreadable, too long or not of its form gives
// false, never a zero or a made-up id.

// The kernel's files (proc(5)).
const (
	bootIDPath   = bootfile.KernelBootIDPath
	uptimePath   = bootfile.KernelUptimePath
	maxProcBytes = bootfile.MaxProcBytes
)

// NewBootSource is the boot source of the machine. It opens nothing until it is asked.
func NewBootSource() clock.BootSource {
	return bootfile.Files{IDPath: bootIDPath, UptimePath: uptimePath}
}

// readWhole reads a whole file of at most limit bytes (bootfile.ReadWhole).
func readWhole(path string, limit int) (string, bool) { return bootfile.ReadWhole(path, limit) }
