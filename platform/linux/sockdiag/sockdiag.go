// Package sockdiag reads the box's established TCP connections over NETLINK_SOCK_DIAG (no
// program, no /proc parsing): the firewall uses it to find the links the owner is connected
// over before it closes anything (brief N-02b, orchestrator 2026-12-03: never lock the owner
// out). Read only; any user may list sockets this way.
package sockdiag

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"slices"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nl"
)

// Conn is one established TCP connection to a local port.
type Conn struct {
	Local  netip.AddrPort
	Remote netip.AddrPort
}

const (
	sockDiagByFamily = 20 // SOCK_DIAG_BY_FAMILY
	reqLen           = 56 // struct inet_diag_req_v2
	msgLen           = 72 // struct inet_diag_msg
	tcpEstablished   = 1
)

var errShort = errors.New("sockdiag: short message")

// Established lists the established TCP connections whose local port is one of ports.
func Established(ctx context.Context, ports []uint16) ([]Conn, error) {
	c, err := nl.Dial(unix.NETLINK_SOCK_DIAG)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	var out []Conn
	for _, fam := range []uint8{unix.AF_INET, unix.AF_INET6} {
		msgs, err := c.Execute(ctx, "tcp connection dump", nl.Message{
			Header: nl.Header{Type: sockDiagByFamily, Flags: nl.FlagDump}, Data: request(fam)})
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			conn, err := Decode(m.Data)
			if err != nil {
				return nil, err
			}
			if slices.Contains(ports, conn.Local.Port()) {
				out = append(out, conn)
			}
		}
	}
	return out, nil
}

func request(fam uint8) []byte {
	b := make([]byte, reqLen)
	b[0], b[1] = fam, unix.IPPROTO_TCP
	binary.NativeEndian.PutUint32(b[4:], 1<<tcpEstablished)
	return b
}

// Decode reads one struct inet_diag_msg.
func Decode(b []byte) (Conn, error) {
	if len(b) < msgLen {
		return Conn{}, errShort
	}
	fam := b[0]
	sport := binary.BigEndian.Uint16(b[4:])
	dport := binary.BigEndian.Uint16(b[6:])
	src, dst := addr(fam, b[8:24]), addr(fam, b[24:40])
	if !src.IsValid() || !dst.IsValid() {
		return Conn{}, errors.New("sockdiag: unknown family")
	}
	return Conn{Local: netip.AddrPortFrom(src, sport), Remote: netip.AddrPortFrom(dst, dport)}, nil
}

func addr(fam uint8, b []byte) netip.Addr {
	switch fam {
	case unix.AF_INET:
		return netip.AddrFrom4([4]byte(b[:4]))
	case unix.AF_INET6:
		return netip.AddrFrom16([16]byte(b[:16])).Unmap()
	}
	return netip.Addr{}
}
