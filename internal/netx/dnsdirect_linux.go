package netx

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"syscall"
	"time"
)

// dnsTry bounds one question to one name server.
const dnsTry = 2 * time.Second

// LookupDirect asks the name servers in turn (at most three) for host's IPv4 addresses, then
// for its IPv6 ones, over a connected UDP socket made with the system calls themselves (no Go
// resolver, package RTPARITY). random gives the query id. A literal is returned as it is.
func LookupDirect(ctx context.Context, servers []netip.AddrPort, host string, random func([]byte) error) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{a.Unmap()}, nil
	}
	for _, qtype := range []uint16{TypeA, TypeAAAA} {
		for i, s := range servers {
			if i == 3 || ctx.Err() != nil {
				break
			}
			if addrs, err := askOne(ctx, s, host, qtype, random); err == nil {
				return addrs, nil
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, ErrDNS
}

func askOne(ctx context.Context, s netip.AddrPort, host string, qtype uint16, random func([]byte) error) ([]netip.Addr, error) {
	var id [2]byte
	if err := random(id[:]); err != nil {
		return nil, err
	}
	q, err := BuildQuery(binary.BigEndian.Uint16(id[:]), host, qtype)
	if err != nil {
		return nil, err
	}
	c, err := udpConn(s)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	deadline := time.Now().Add(dnsTry)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := c.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if _, err := c.Write(q); err != nil {
		return nil, err
	}
	buf := make([]byte, 1232)
	for {
		n, err := c.Read(buf) // a connected socket: only s's datagrams arrive
		if err != nil {
			return nil, err
		}
		if addrs, err := ParseAnswer(q, buf[:n], qtype); err == nil || n >= 2 && binary.BigEndian.Uint16(buf) == binary.BigEndian.Uint16(q) {
			return addrs, err
		}
	}
}

// udpConn is a UDP socket connected to s (connect(2) on a datagram socket only sets the peer).
func udpConn(s netip.AddrPort) (net.Conn, error) {
	family := syscall.AF_INET
	if s.Addr().Is6() {
		family = syscall.AF_INET6
	}
	fd, err := syscall.Socket(family, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	if err := syscall.Connect(fd, sockaddr(s)); err != nil {
		_ = syscall.Close(fd)
		return nil, os.NewSyscallError("connect", err)
	}
	f := os.NewFile(uintptr(fd), "udp") // #nosec G115 -- a descriptor is not negative
	defer func() { _ = f.Close() }()
	return net.FileConn(f)
}
