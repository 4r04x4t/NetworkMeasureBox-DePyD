package reach

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// echoMax bounds one read: an IPv4 header (at most 60 bytes) and a short echo.
const echoMax = 256

// Ping is the system's Pinger: an ICMPv4 echo socket pinned to link. nmb-netd holds CAP_NET_RAW,
// so a raw socket is used (no ping_group_range needed); only echo replies from dst with this
// socket's identifier and a sent sequence count. count is 1..10.
func Ping(ctx context.Context, link string, dst netip.Addr, count int, wait time.Duration) Echo {
	e := Echo{Link: link, Target: dst.String()}
	if !dst.Is4() || count < 1 || count > 10 {
		e.Reason = "no_target"
		return e
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.IPPROTO_ICMP)
	if err != nil {
		e.Reason = "socket"
		return e
	}
	f := os.NewFile(uintptr(fd), "icmp") // #nosec G115 -- a descriptor is not negative
	defer func() { _ = f.Close() }()
	if unix.BindToDevice(fd, link) != nil {
		e.Reason = "socket"
		return e
	}
	id := uint16(os.Getpid()) // #nosec G115 -- the identifier is 16 bits by definition
	var total float64
	for seq := 1; seq <= count && ctx.Err() == nil; seq++ {
		e.Sent++
		rtt, ok := once(fd, dst, id, uint16(seq), wait) // #nosec G115 -- seq <= 10
		if !ok {
			continue
		}
		ms := float64(rtt.Microseconds()) / 1000
		if e.Got == 0 || ms < e.MinMs {
			e.MinMs = ms
		}
		e.MaxMs = max(e.MaxMs, ms)
		total += ms
		e.Got++
	}
	if e.Got > 0 {
		e.AvgMs = total / float64(e.Got)
	}
	return e
}

// once sends one echo request and waits up to wait for its reply.
func once(fd int, dst netip.Addr, id, seq uint16, wait time.Duration) (time.Duration, bool) {
	msg := make([]byte, 16)
	msg[0] = 8 // echo request
	binary.BigEndian.PutUint16(msg[4:], id)
	binary.BigEndian.PutUint16(msg[6:], seq)
	binary.BigEndian.PutUint16(msg[2:], checksum(msg))
	start := time.Now()
	if unix.Sendto(fd, msg, 0, &unix.SockaddrInet4{Addr: dst.As4()}) != nil {
		return 0, false
	}
	end := start.Add(wait)
	buf := make([]byte, echoMax)
	for {
		left := time.Until(end)
		if left <= 0 {
			return 0, false
		}
		tv := unix.NsecToTimeval(left.Nanoseconds())
		if unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv) != nil {
			return 0, false
		}
		n, from, err := unix.Recvfrom(fd, buf, 0)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return 0, false
		}
		if sa, ok := from.(*unix.SockaddrInet4); ok && sa.Addr == dst.As4() && isReply(buf[:n], id, seq) {
			return time.Since(start), true
		}
	}
}

// isReply: an IPv4 packet carrying an echo reply with id and seq.
func isReply(b []byte, id, seq uint16) bool {
	if len(b) < 20 || b[0]>>4 != 4 {
		return false
	}
	hl := int(b[0]&0x0f) * 4
	if hl < 20 || len(b) < hl+8 {
		return false
	}
	m := b[hl:]
	return m[0] == 0 && binary.BigEndian.Uint16(m[4:]) == id && binary.BigEndian.Uint16(m[6:]) == seq
}

func checksum(b []byte) uint16 {
	var s uint32
	for i := 0; i+1 < len(b); i += 2 {
		s += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		s += uint32(b[len(b)-1]) << 8
	}
	for s>>16 != 0 {
		s = s&0xffff + s>>16
	}
	return ^uint16(s)
}

// Dial is the system's Dialer: a TCP connect pinned to link. Only a completed connect counts: a
// reset may come from a firewall on the way in the host's name.
func Dial(ctx context.Context, link string, dst netip.AddrPort, wait time.Duration) bool {
	d := net.Dialer{Timeout: wait, Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = unix.BindToDevice(int(fd), link) }); err != nil { // #nosec G115 -- a descriptor
			return err
		}
		return serr
	}}
	c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(dst.Addr().String(), strconv.Itoa(int(dst.Port()))))
	if err == nil {
		_ = c.Close()
		return true
	}
	return false
}
