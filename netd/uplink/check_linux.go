package uplink

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"nmb/internal/clock"
	"os"
	"syscall"
	"time"

	"nmb/internal/probe/echo"
)

// CheckWait is the longest wait for an echo reply (Python's ping -W 2).
const CheckWait = 2 * time.Second

// Errors of Check. ErrUnavailable is a check that could not be made (the socket was refused,
// the arguments are invalid): it says nothing of the link.
var (
	ErrNoReply     = errors.New("uplink: no echo reply")
	ErrUnavailable = errors.New("uplink: echo check unavailable")
)

// Check sends one ICMP echo request to the IPv4 target out of link and waits up to wait for its
// reply (a socket deadline is the kernel's real time, so it is taken here, not from a clock). It uses a datagram ("ping") socket bound to the link with SO_BINDTODEVICE, never a
// raw socket: the kernel keeps the identifier, fills the checksum and hands the socket only the
// replies to it (the probe's socket, internal/probe/sock). A check that cannot be
// made is ErrUnavailable (the caller calls the health unknown, never failing); a bind to a link
// that is gone, a send error and a missing reply are failures.
func Check(clk clock.Clock, link string, target netip.Addr, wait time.Duration) error {
	if !validLink(link) || !target.Is4() {
		return fmt.Errorf("%w: link %q target %v", ErrUnavailable, link, target)
	}
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, syscall.IPPROTO_ICMP)
	if err != nil {
		return fmt.Errorf("%w: socket: %w", ErrUnavailable, err)
	}
	f := os.NewFile(uintptr(fd), "uplink-echo") // #nosec G115 -- a descriptor is not negative
	defer func() { _ = f.Close() }()
	if err := syscall.SetsockoptString(fd, syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, link); err != nil {
		return fmt.Errorf("uplink: bind to %q: %w", link, err) // the link is gone: a failure
	}
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	if err := f.SetDeadline(clk.Wall().Add(wait)); err != nil {
		return err
	}
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	tok := echo.Token{Nonce: binary.BigEndian.Uint64(nonce[:])}
	msg, err := echo.Build(make([]byte, echo.MsgLen), echo.V4, 1, tok, 0)
	if err != nil {
		return err
	}
	sa := &syscall.SockaddrInet4{Addr: target.As4()}
	var serr error
	if err := rc.Write(func(fd uintptr) bool {
		serr = syscall.Sendto(int(fd), msg, 0, sa) // #nosec G115 -- the descriptor of this socket
		return !errors.Is(serr, syscall.EAGAIN)
	}); err != nil {
		return err
	}
	if serr != nil {
		return fmt.Errorf("uplink: send: %w", serr)
	}
	return await(rc, target, tok)
}

// await reads until the reply of tok from target comes; the deadline ends the wait.
func await(rc syscall.RawConn, target netip.Addr, tok echo.Token) error {
	buf := make([]byte, 512)
	for {
		var n int
		var from syscall.Sockaddr
		var rerr error
		if err := rc.Read(func(fd uintptr) bool {
			n, from, rerr = syscall.Recvfrom(int(fd), buf, 0) // #nosec G115 -- the descriptor of this socket
			return !errors.Is(rerr, syscall.EAGAIN)
		}); err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return ErrNoReply
			}
			return err
		}
		if rerr != nil {
			continue // an ICMP error the kernel reports on the socket: wait on to the deadline
		}
		sa, ok := from.(*syscall.SockaddrInet4)
		if !ok || netip.AddrFrom4(sa.Addr) != target {
			continue
		}
		if r, err := echo.Parse(buf[:n], echo.V4); err == nil && r.Token == tok {
			return nil
		}
	}
}

// validLink is a kernel link name (at most 15 bytes, no "/", no white space, not "." or "..").
func validLink(s string) bool {
	if s == "" || len(s) > 15 || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c <= ' ' || c == '/' || c == ':' || c >= 0x7f {
			return false
		}
	}
	return true
}
