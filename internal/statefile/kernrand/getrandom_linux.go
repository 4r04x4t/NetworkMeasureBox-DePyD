//go:build linux && (mips || mipsle || amd64 || arm64 || arm)

package kernrand

import (
	"syscall"
	"unsafe"
)

// getrandom is one getrandom(p, len(p), flags) of the kernel; p is not empty (fill's loop).
// The number is this architecture's (sysnum_linux_*.go).
func getrandom(p []byte, flags uintptr) (int, syscall.Errno) {
	n, _, errno := syscall.Syscall(sysGetrandom, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)), flags) // #nosec G103 -- getrandom(2) takes a pointer to the buffer it fills
	if errno != 0 {
		return 0, errno
	}
	return int(n), 0
}
