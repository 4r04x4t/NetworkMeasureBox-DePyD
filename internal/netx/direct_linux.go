package netx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"syscall"
	"time"
)

// DialDirect connects a TCP socket like DialContext (the same addresses, networks and pinning),
// but with the system calls themselves instead of net.Dialer (package M-04a, brief M-04a
// section 6): socket(2) non-blocking, SO_BINDTODEVICE when pinned, connect(2), the wait for the
// connection on Go's poller through an os.File, SO_ERROR, then net.FileConn. It links none of
// Go's name resolver, which net.Dialer brings in even for an IP literal (about 150 KB of the
// router build). ctx ends the wait; the descriptor is always closed on an error.
func (d Dialer) DialDirect(ctx context.Context, network, addr string) (net.Conn, error) {
	ap, err := checkAddr(network, addr, "tcp")
	if err != nil {
		return nil, err
	}
	if d.Link != "" {
		if err := checkLink(d.Link); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, opError(network, ap, err)
	}
	fd, err := d.socket(ap)
	if err != nil {
		return nil, opError(network, ap, err)
	}
	f := os.NewFile(uintptr(fd), "tcp") // #nosec G115 -- a descriptor is not negative
	defer func() { _ = f.Close() }()
	if err := connect(ctx, f, ap); err != nil {
		return nil, opError(network, ap, err)
	}
	c, err := net.FileConn(f)
	if err != nil {
		return nil, opError(network, ap, err)
	}
	return c, nil
}

// socket makes the non-blocking stream socket of ap's family, pinned when the dialer is.
func (d Dialer) socket(ap netip.AddrPort) (int, error) {
	family := syscall.AF_INET
	if ap.Addr().Is6() {
		family = syscall.AF_INET6
	}
	fd, err := syscall.Socket(family, syscall.SOCK_STREAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return -1, os.NewSyscallError("socket", err)
	}
	if d.Link == "" {
		return fd, nil
	}
	bind := d.bind
	if bind == nil {
		bind = bindToDevice
	}
	if err := bind(fd, d.Link); err != nil {
		_ = syscall.Close(fd)
		return -1, fmt.Errorf("netx: bind to link %q: %w", d.Link, err)
	}
	return fd, nil
}

// pastDeadline is a deadline that has passed: it wakes a wait on the poller at once, without a
// reading of the wall clock.
func pastDeadline() time.Time { return time.Unix(1, 0) }

// connect starts the connection and waits until it is made or refused (Go's own order: the
// descriptor on the poller first, then connect, EINPROGRESS, wait for writable, SO_ERROR,
// getpeername), or until ctx ends. connect(2) runs inside the poller's write callback, so the
// edge of the connection's end comes after the poller is armed (an edge before it is lost).
func connect(ctx context.Context, f *os.File, ap netip.AddrPort) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = f.SetWriteDeadline(pastDeadline()) })
	defer stop()
	var result error
	started := false
	werr := rc.Write(func(fd uintptr) bool {
		if !started {
			started = true
			err := syscall.Connect(int(fd), sockaddr(ap)) // #nosec G115 -- a descriptor fits int
			switch {
			case err == nil:
				return true
			case errors.Is(err, syscall.EINPROGRESS):
				return false
			default:
				result = os.NewSyscallError("connect", err)
				return true
			}
		}
		done, err := connected(int(fd)) // #nosec G115 -- a descriptor fits int
		result = err
		return done
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if werr != nil {
		return werr
	}
	return result
}

// connected reads the outcome of a connect: done with nil when made, done with the error when
// refused, not done while it is still in progress.
func connected(fd int) (bool, error) {
	n, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_ERROR)
	if err != nil {
		return true, os.NewSyscallError("getsockopt", err)
	}
	switch e := syscall.Errno(n); e { // #nosec G115 -- an errno
	case syscall.EINPROGRESS, syscall.EALREADY, syscall.EINTR:
		return false, nil
	case 0, syscall.EISCONN:
		if _, err := syscall.Getpeername(fd); err == nil {
			return true, nil
		} else if !errors.Is(err, syscall.ENOTCONN) {
			return true, os.NewSyscallError("getpeername", err)
		}
		return false, nil
	default:
		return true, os.NewSyscallError("connect", e)
	}
}

// sockaddr is ap as the kernel takes it.
func sockaddr(ap netip.AddrPort) syscall.Sockaddr {
	if ap.Addr().Is4() {
		return &syscall.SockaddrInet4{Port: int(ap.Port()), Addr: ap.Addr().As4()}
	}
	return &syscall.SockaddrInet6{Port: int(ap.Port()), Addr: ap.Addr().As16()}
}

// opError is the dial's error in net's form, so that callers classify it as they classify
// net.Dialer's (a *net.OpError, never a *net.DNSError).
func opError(network string, ap netip.AddrPort, err error) error {
	return &net.OpError{Op: "dial", Net: network, Addr: net.TCPAddrFromAddrPort(ap), Err: err}
}
