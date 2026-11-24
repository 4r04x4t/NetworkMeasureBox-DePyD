// Package sock is the probe's ICMP echo socket on Linux (package M-01, brief docs/briefs/M-01.md
// 3.4.1, 6.2, 6.5; decision D1 of docs/briefs/M-01-notes.md): a datagram ("ping") socket,
// AF_INET/SOCK_DGRAM/IPPROTO_ICMP or AF_INET6/IPPROTO_ICMPV6, never a raw one. The kernel then
// keeps the identifier (the socket's port), fills the checksum and hands the socket only the
// replies to its own identifier; the process needs no capability, only a group inside
// net.ipv4.ping_group_range (EACCES otherwise).
//
// One reader goroutine per socket waits in the runtime's poller, reads each datagram with its
// control data (the kernel's receive timestamp, SO_TIMESTAMPNS_NEW, else the old form), reads
// the clock right after the read returns, and hands a fixed-size Packet to a bounded channel: a
// full channel drops the packet and counts it. Buffers are made once; the only allocation per
// datagram is the source address the syscall package returns.
package sock

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"sync/atomic"
	"syscall"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
)

// Sizes (brief 9: a fixed 2,048-byte read buffer).
const (
	readBufBytes = 2048
	oobBytes     = 64
	// HeadLen is how much of a datagram a Packet keeps: what echo.Parse looks at.
	HeadLen = echo.MinReplyLen
)

// Stamps says which receive timestamps the socket gives.
type Stamps uint8

// The timestamp modes, as codes for the status.
const (
	StampsNone Stamps = iota
	StampsOld
	StampsNew
)

// Code is the stamps mode as a status code.
func (s Stamps) Code() string {
	switch s {
	case StampsNew:
		return "new"
	case StampsOld:
		return "old"
	}
	return "none"
}

// Packet is one datagram as the reader saw it.
type Packet struct {
	N        int // bytes read (at most the read buffer; Trunc says when the datagram was longer)
	Head     [HeadLen]byte
	From     netip.Addr
	KernelNs int64
	KernelOK bool
	Trunc    bool // MSG_TRUNC: the datagram did not fit
	Mono     clock.Mono
	WallNs   int64
}

// Socket is one open echo socket.
type Socket struct {
	fam     echo.Family
	f       *os.File
	rc      syscall.RawConn
	out     chan Packet
	stamps  Stamps
	rcvbuf  int
	clk     clock.Clock
	dropped atomic.Uint64 // packets the full channel did not take
	errors  atomic.Uint64 // reads that failed (an ICMP error the kernel reports on the socket)
	sa4     syscall.SockaddrInet4
	sa6     syscall.SockaddrInet6
}

// ErrNotPermitted is the error of a socket the kernel refused (EACCES: the process's groups are outside
// net.ipv4.ping_group_range; EPERM: a filter refused it).
var ErrNotPermitted = errors.New("sock: ICMP datagram socket not permitted")

// Open makes the socket of fam with a receive buffer of rcvbuf bytes and a channel of queue
// packets, and starts its reader.
func Open(fam echo.Family, rcvbuf, queue int, clk clock.Clock) (*Socket, error) {
	domain, proto, err := familyArgs(fam)
	if err != nil {
		return nil, err
	}
	fd, err := syscall.Socket(domain, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, proto)
	if err != nil {
		if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
			return nil, fmt.Errorf("%w: %w", ErrNotPermitted, err)
		}
		return nil, fmt.Errorf("sock: socket: %w", err)
	}
	s := &Socket{fam: fam, out: make(chan Packet, queue), clk: clk}
	s.stamps = enableStamps(fd)
	if rcvbuf > 0 {
		_ = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_RCVBUF, rcvbuf)
	}
	if v, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_RCVBUF); err == nil {
		s.rcvbuf = v
	}
	s.f = os.NewFile(uintptr(fd), "icmp") // #nosec G115 -- a descriptor is not negative
	if s.rc, err = s.f.SyscallConn(); err != nil {
		_ = s.f.Close()
		return nil, fmt.Errorf("sock: raw conn: %w", err)
	}
	go s.read()
	return s, nil
}

func familyArgs(fam echo.Family) (domain, proto int, err error) {
	switch fam {
	case echo.V4:
		return syscall.AF_INET, syscall.IPPROTO_ICMP, nil
	case echo.V6:
		return syscall.AF_INET6, syscall.IPPROTO_ICMPV6, nil
	}
	return 0, 0, echo.ErrFamily
}

// enableStamps asks for the new receive timestamp, else the old one.
func enableStamps(fd int) Stamps {
	if syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, soTimestampnsNew, 1) == nil {
		return StampsNew
	}
	if syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, soTimestampnsOld, 1) == nil {
		return StampsOld
	}
	return StampsNone
}

// Stamps is the timestamp mode the kernel accepted.
func (s *Socket) Stamps() Stamps { return s.stamps }

// RcvBuf is the receive buffer the kernel gives (bytes, as getsockopt reports it; 0 when unknown).
func (s *Socket) RcvBuf() int { return s.rcvbuf }

// Packets is the channel of received datagrams; it is closed when the reader ends.
func (s *Socket) Packets() <-chan Packet { return s.out }

// Dropped counts the packets the full channel did not take.
func (s *Socket) Dropped() uint64 { return s.dropped.Load() }

// ReadErrors counts the reads that failed.
func (s *Socket) ReadErrors() uint64 { return s.errors.Load() }

// Send sends one echo request to dst. EAGAIN is returned as it is: the caller counts it as not
// measured. Only the engine's goroutine sends.
func (s *Socket) Send(b []byte, dst netip.Addr) error {
	sa, err := s.sockaddr(dst)
	if err != nil {
		return err
	}
	var serr error
	if err := s.rc.Write(func(fd uintptr) bool {
		serr = syscall.Sendto(int(fd), b, 0, sa) // #nosec G115 -- the descriptor of this socket
		return true
	}); err != nil {
		return err
	}
	return serr
}

func (s *Socket) sockaddr(dst netip.Addr) (syscall.Sockaddr, error) {
	switch {
	case s.fam == echo.V4 && dst.Is4():
		s.sa4.Addr = dst.As4()
		return &s.sa4, nil
	case s.fam == echo.V6 && dst.Is6() && !dst.Is4In6():
		s.sa6.Addr = dst.As16()
		return &s.sa6, nil
	}
	return nil, syscall.EAFNOSUPPORT
}

// Close closes the socket; the reader ends and closes the channel.
func (s *Socket) Close() error { return s.f.Close() }

// read is the reader goroutine.
func (s *Socket) read() {
	defer close(s.out)
	buf := make([]byte, readBufBytes)
	oob := make([]byte, oobBytes)
	for {
		var n, oobn, flags int
		var from syscall.Sockaddr
		var rerr error
		err := s.rc.Read(func(fd uintptr) bool {
			n, oobn, flags, from, rerr = syscall.Recvmsg(int(fd), buf, oob, 0) // #nosec G115 -- the descriptor of this socket
			return !errors.Is(rerr, syscall.EAGAIN)
		})
		if err != nil {
			return // closed
		}
		if rerr != nil {
			s.errors.Add(1)
			continue
		}
		p := Packet{N: n, Mono: s.clk.Mono(), WallNs: s.clk.Wall().UnixNano(), Trunc: flags&syscall.MSG_TRUNC != 0}
		copy(p.Head[:], buf[:min(n, HeadLen)])
		p.From = fromAddr(from)
		if flags&syscall.MSG_CTRUNC == 0 {
			p.KernelNs, p.KernelOK = KernelStamp(oob[:oobn])
		}
		select {
		case s.out <- p:
		default:
			s.dropped.Add(1)
		}
	}
}

func fromAddr(sa syscall.Sockaddr) netip.Addr {
	switch a := sa.(type) {
	case *syscall.SockaddrInet4:
		return netip.AddrFrom4(a.Addr)
	case *syscall.SockaddrInet6:
		return netip.AddrFrom16(a.Addr)
	}
	return netip.Addr{}
}
