//go:build !router && linux

package fastcom

import (
	"syscall"
)

// smallRcvBuf sets SO_RCVBUF of the listening socket to failUpBuffer; accepted sockets inherit it.
func smallRcvBuf(_, _ string, c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, failUpBuffer) // #nosec G115 -- a socket descriptor
	})
	if err != nil {
		return err
	}
	return serr
}
