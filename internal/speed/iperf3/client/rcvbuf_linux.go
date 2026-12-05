//go:build linux

package client

import (
	"syscall"
	"unsafe"
)

// sockRecvBuf sets SO_RCVBUF (when set > 0) and reads it back with getsockopt(2): the value
// the kernel holds, which is the request doubled and clamped, or the autotuned size.
func sockRecvBuf(conn any, set int) (int, bool) {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return 0, false
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var v int32
	n := uint32(unsafe.Sizeof(v))
	var serr error
	var errno syscall.Errno
	cerr := raw.Control(func(fd uintptr) {
		if set > 0 {
			serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, set)
		}
		_, _, errno = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, syscall.SOL_SOCKET, syscall.SO_RCVBUF,
			uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&n)), 0) // #nosec G103 -- getsockopt(2) writes the value and its length back
	})
	if cerr != nil || serr != nil || errno != 0 || v <= 0 {
		return 0, false
	}
	return int(v), true
}
