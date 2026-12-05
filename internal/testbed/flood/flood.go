//go:build linux

// Package flood sends test floods from raw sockets inside a test namespace (SEC-FLOOD): TCP
// SYNs and ICMP echo requests to one IPv4 address. Test code only; it needs CAP_NET_RAW in the
// namespace, which the netns bed gives.
package flood

import (
	"encoding/binary"
	"net/netip"

	"golang.org/x/sys/unix"
)

// SYN sends n TCP SYNs from src to dst, each from another source port; it reports how many the
// kernel took.
func SYN(src netip.Addr, dst netip.AddrPort, n int) (int, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_RAW, unix.IPPROTO_TCP)
	if err != nil {
		return 0, err
	}
	defer func() { _ = unix.Close(fd) }()
	to := &unix.SockaddrInet4{Addr: dst.Addr().As4()}
	sent := 0
	for i := range n {
		seg := make([]byte, synLen)
		binary.BigEndian.PutUint16(seg[0:], uint16(20000+i%40000)) // #nosec G115 -- bounded
		binary.BigEndian.PutUint16(seg[2:], dst.Port())
		binary.BigEndian.PutUint32(seg[4:], uint32(i)*7919) // #nosec G115 -- any sequence number
		seg[12] = 5 << 4
		seg[13] = 0x02 // SYN
		binary.BigEndian.PutUint16(seg[14:], 65535)
		binary.BigEndian.PutUint16(seg[16:], tcpSum(src.As4(), dst.Addr().As4(), seg))
		if unix.Sendto(fd, seg, unix.MSG_DONTWAIT, to) == nil {
			sent++
		}
	}
	return sent, nil
}

// Echo sends n ICMP echo requests to dst; it reports how many the kernel took.
func Echo(dst netip.Addr, n int) (int, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_RAW, unix.IPPROTO_ICMP)
	if err != nil {
		return 0, err
	}
	defer func() { _ = unix.Close(fd) }()
	to := &unix.SockaddrInet4{Addr: dst.As4()}
	sent := 0
	for i := range n {
		p := make([]byte, 16)
		p[0] = 8
		binary.BigEndian.PutUint16(p[4:], 0x4e4d)
		binary.BigEndian.PutUint16(p[6:], uint16(i)) // #nosec G115 -- wraps on purpose
		binary.BigEndian.PutUint16(p[2:], sum(p, 0))
		if unix.Sendto(fd, p, unix.MSG_DONTWAIT, to) == nil {
			sent++
		}
	}
	return sent, nil
}

// synLen is the bare SYN header the flood sends (no options); tcpSum is only used for it.
const synLen = 20

func tcpSum(src, dst [4]byte, seg []byte) uint16 {
	ph := append(append(append([]byte{}, src[:]...), dst[:]...), 0, unix.IPPROTO_TCP, 0, synLen)
	return sum(seg, partial(ph))
}

func partial(b []byte) uint32 {
	var s uint32
	for i := 0; i+1 < len(b); i += 2 {
		s += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		s += uint32(b[len(b)-1]) << 8
	}
	return s
}

func sum(b []byte, start uint32) uint16 {
	s := start + partial(b)
	for s>>16 != 0 {
		s = s&0xffff + s>>16
	}
	return ^uint16(s) // #nosec G115 -- folded to 16 bits
}
