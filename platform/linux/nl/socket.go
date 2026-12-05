package nl

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// MaxDatagram is the largest datagram read (brief N-01 5.6: a 64 KiB read buffer is the usual
// size; a dump datagram is at most 32 KiB on Linux 6.12, a generic netlink reply may be larger).
// A bigger one is consumed and reported, never allocated.
const MaxDatagram = 1 << 20

// startBuf is the first size of a socket's read buffer.
const startBuf = 64 * 1024

// socket is one netlink socket as the codec uses it; the real one is sysSocket, tests use a
// scripted one.
type socket interface {
	send(b []byte) error
	// recv reads one datagram with the flags (unix.MSG_PEEK, unix.MSG_TRUNC); n is the
	// datagram's full length when MSG_TRUNC is asked, rflags the flags the kernel returned,
	// sender the sender's port id and fromKernel whether that address is a netlink one.
	recv(b []byte, flags int) (n, rflags int, sender uint32, netlinkFrom bool, err error)
	setTimeout(d time.Duration) error
	close() error
}

// sysSocket is a real AF_NETLINK socket.
type sysSocket struct{ fd int }

func (s sysSocket) send(b []byte) error {
	_, err := unix.Write(s.fd, b)
	return err
}

func (s sysSocket) recv(b []byte, flags int) (int, int, uint32, bool, error) {
	n, _, rflags, from, err := unix.Recvmsg(s.fd, b, nil, flags)
	for errors.Is(err, unix.EINTR) {
		n, _, rflags, from, err = unix.Recvmsg(s.fd, b, nil, flags)
	}
	if err != nil {
		return 0, 0, 0, false, err
	}
	sa, ok := from.(*unix.SockaddrNetlink)
	if !ok {
		return n, rflags, 0, false, nil
	}
	return n, rflags, sa.Pid, true, nil
}

func (s sysSocket) setTimeout(d time.Duration) error {
	tv := unix.NsecToTimeval(max(d, time.Millisecond).Nanoseconds())
	return unix.SetsockoptTimeval(s.fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv)
}

func (s sysSocket) close() error { return unix.Close(s.fd) }

// openSocket makes a netlink socket of the protocol, bound with a port id the kernel assigns
// and connected to the kernel (port id 0), so the kernel refuses unicast datagrams of other
// processes to it (net/netlink/af_netlink.c, netlink_getsockbyportid: a connected socket
// takes only its peer). It returns the socket and its port id.
func openSocket(proto int) (sysSocket, uint32, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, proto)
	if err != nil {
		return sysSocket{}, 0, sysError("netlink socket", protoName(proto), err)
	}
	s := sysSocket{fd: fd}
	pid, err := bindConnect(fd)
	if err != nil {
		_ = s.close()
		return sysSocket{}, 0, sysError("netlink bind", protoName(proto), err)
	}
	// Extended acknowledgements give the kernel's error text; an older kernel refuses the
	// option and the errors come without text.
	_ = unix.SetsockoptInt(fd, unix.SOL_NETLINK, unix.NETLINK_EXT_ACK, 1)
	return s, pid, nil
}

func bindConnect(fd int) (uint32, error) {
	kernel := &unix.SockaddrNetlink{Family: unix.AF_NETLINK}
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return 0, err
	}
	if err := unix.Connect(fd, kernel); err != nil {
		return 0, err
	}
	sa, err := unix.Getsockname(fd)
	if err != nil {
		return 0, err
	}
	own, ok := sa.(*unix.SockaddrNetlink)
	if !ok {
		return 0, fmt.Errorf("%w: socket name of family %T", ErrMalformed, sa)
	}
	return own.Pid, nil
}

// protoName names the netlink protocols the native build opens, for errors.
func protoName(proto int) string {
	switch proto {
	case unix.NETLINK_ROUTE:
		return "NETLINK_ROUTE"
	case unix.NETLINK_GENERIC:
		return "NETLINK_GENERIC"
	case unix.NETLINK_NETFILTER:
		return "NETLINK_NETFILTER"
	}
	return fmt.Sprintf("netlink protocol %d", proto)
}

// Errors of reading one datagram.
var (
	errTruncated = errors.New("nl: a datagram was truncated")
	errTooLarge  = errors.New("nl: a datagram is larger than the read limit")
	errTimedOut  = errors.New("nl: no answer before the deadline")
)

// reader reads whole datagrams from the kernel into a buffer that grows up to MaxDatagram.
type reader struct {
	s      socket
	buf    []byte
	forged func() // counts a datagram from a sender other than the kernel
}

// next returns the next datagram of the kernel, as a fresh copy (the messages point into it).
// Datagrams of other senders are dropped and counted. EAGAIN (the receive timeout) is
// errTimedOut; a datagram over MaxDatagram is consumed and errTooLarge; one the kernel cut is
// errTruncated.
func (r *reader) next() ([]byte, error) {
	for {
		b, sender, netlinkFrom, err := r.one()
		if err != nil {
			return nil, err
		}
		if !netlinkFrom || sender != 0 {
			r.forged()
			continue
		}
		return b, nil
	}
}

func (r *reader) one() ([]byte, uint32, bool, error) {
	if r.buf == nil {
		r.buf = make([]byte, startBuf)
	}
	n, _, _, _, err := r.s.recv(r.buf, unix.MSG_PEEK|unix.MSG_TRUNC)
	if err != nil {
		return nil, 0, false, recvError(err)
	}
	if n > MaxDatagram {
		_, _, _, _, _ = r.s.recv(r.buf[:1], 0) // consume it; its content is lost
		return nil, 0, false, errTooLarge
	}
	if n > len(r.buf) {
		r.buf = make([]byte, n)
	}
	got, rflags, sender, netlinkFrom, err := r.s.recv(r.buf, unix.MSG_TRUNC)
	if err != nil {
		return nil, 0, false, recvError(err)
	}
	if rflags&unix.MSG_TRUNC != 0 || got > len(r.buf) {
		return nil, 0, false, errTruncated
	}
	return append([]byte(nil), r.buf[:got]...), sender, netlinkFrom, nil
}

func recvError(err error) error {
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
		return errTimedOut
	}
	return err
}
