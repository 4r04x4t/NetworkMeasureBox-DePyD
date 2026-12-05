//go:build !router && linux

package fastcom

import (
	"net"
	"syscall"
	"unsafe"
)

// siocOutq is SIOCOUTQ (= TIOCOUTQ): bytes in the send queue not yet acknowledged by the peer
// (linux/sockios.h; brief 3.3, S-12). The general build's targets (x86-64, arm, arm64) share
// the asm-generic value.
const siocOutq = 0x5411

// outq reads SIOCOUTQ of a TCP connection; false when it cannot be read.
func outq(c net.Conn) (uint64, bool) {
	sc, ok := c.(syscall.Conn)
	if !ok {
		return 0, false
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var v int32
	var errno syscall.Errno
	err = rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, siocOutq, uintptr(unsafe.Pointer(&v))) // #nosec G103 -- ioctl(2) fills an int
	})
	if err != nil || errno != 0 || v < 0 {
		return 0, false
	}
	return uint64(v), true
}
