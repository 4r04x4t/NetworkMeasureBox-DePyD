package dhcpc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/netd/dhcpd"
)

// UDP is the client's link: requests go out on a UDP socket on port 68 bound to the link
// (dhcpd.Listen: SO_BINDTODEVICE, SO_BROADCAST; CAP_NET_BIND_SERVICE), answers come in on a
// packet socket of the link (CAP_NET_RAW) with a kernel filter that passes only unfragmented
// IPv4 UDP to port 68. The packet socket is needed: before the link has an address, the
// kernel's reverse-path check and the guard's would drop the server's answer on the IP path,
// which is why real clients read DHCP there too. Nothing else is read from the link.
type UDP struct {
	c      *net.UDPConn
	fd     int
	ifi    int
	closed atomic.Bool
	fdDone bool // the reading goroutine closed the packet socket
}

// filter is the classic BPF program on the IP header (SOCK_DGRAM): protocol 17, no fragment,
// UDP destination port 68.
var filter = []unix.SockFilter{
	{Code: 0x30, K: 9},                    // ldb [9]
	{Code: 0x15, Jt: 0, Jf: 5, K: 17},     // jeq #17
	{Code: 0x28, K: 6},                    // ldh [6]
	{Code: 0x45, Jt: 3, Jf: 0, K: 0x3fff}, // jset #0x3fff: a fragment
	{Code: 0xb1, K: 0},                    // ldxb 4*([0]&0xf)
	{Code: 0x48, K: 2},                    // ldh [x+2]
	{Code: 0x15, Jt: 0, Jf: 1, K: 68},     // jeq #68
	{Code: 0x06, K: 0xffff},               // ret all
	{Code: 0x06, K: 0},                    // ret none
}

// Open opens both sockets on link.
func Open(link string) (*UDP, error) {
	ifi, err := net.InterfaceByName(link)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, int(htons(unix.ETH_P_IP)))
	if err != nil {
		return nil, fmt.Errorf("dhcp packet socket: %w", err)
	}
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]} // #nosec G115 -- 9 instructions
	if err := unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &prog); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("dhcp packet filter: %w", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_IP), Ifindex: ifi.Index}); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("dhcp packet bind: %w", err)
	}
	tv := unix.NsecToTimeval(int64(recvTick))
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	c, err := dhcpd.Listen(link, 68)
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return &UDP{c: c, fd: fd, ifi: ifi.Index}, nil
}

// recvTick bounds one wait of Recv, so that Close ends it within that time.
const recvTick = time.Second

func htons(v uint16) uint16 { return v<<8 | v>>8 }

// Send sends b to port 67 of to. A broadcast goes out on the packet socket with an IPv4 source
// of the message's ciaddr, 0.0.0.0 before a lease (RFC 2131 4.1): through the IP path the
// kernel would take the address of another link (the LAN's) as the source, and the server's
// side would drop it. A unicast (RENEWING) goes on the UDP socket from the leased address.
func (u *UDP) Send(b []byte, to netip.Addr) error {
	if to != limited || len(b) < 16 {
		_, err := u.c.WriteToUDPAddrPort(b, netip.AddrPortFrom(to, 67))
		return err
	}
	pkt := frame(netip.AddrFrom4([4]byte(b[12:16])), limited, b)
	ll := &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_IP), Ifindex: u.ifi, Halen: 6, Addr: [8]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}}
	return unix.Sendto(u.fd, pkt, 0, ll)
}

var limited = netip.AddrFrom4([4]byte{255, 255, 255, 255})

// frame is the IPv4 and UDP (68 to 67) headers with their checksums around payload.
func frame(src, dst netip.Addr, payload []byte) []byte {
	ulen := 8 + len(payload)
	b := make([]byte, 20+ulen)
	b[0], b[8], b[9] = 0x45, 64, 17
	binary.BigEndian.PutUint16(b[2:], uint16(len(b))) // #nosec G115 -- at most 1528
	s4, d4 := src.As4(), dst.As4()
	copy(b[12:16], s4[:])
	copy(b[16:20], d4[:])
	binary.BigEndian.PutUint16(b[10:], checksum(b[:20], 0))
	u := b[20:]
	binary.BigEndian.PutUint16(u[0:], 68)
	binary.BigEndian.PutUint16(u[2:], 67)
	binary.BigEndian.PutUint16(u[4:], uint16(ulen)) // #nosec G115 -- bounded
	copy(u[8:], payload)
	pseudo := uint32(17) + uint32(ulen) // #nosec G115 -- at most 1508
	for i := 12; i < 20; i += 2 {
		pseudo += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	c := checksum(u, pseudo)
	if c == 0 {
		c = 0xffff
	}
	binary.BigEndian.PutUint16(u[6:], c)
	return b
}

// checksum is the Internet checksum of b with the starting sum.
func checksum(b []byte, sum uint32) uint16 {
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

// Recv reads the next answer from a server port: the IPv4 and UDP headers are checked (version,
// lengths, no fragment, protocol, ports 67 to 68) and the BOOTP payload returned. The packets
// the box sends itself are skipped.
func (u *UDP) Recv() ([]byte, error) {
	for {
		p, _, err := u.recvOnce()
		if p != nil || err != nil {
			return p, err
		}
	}
}

// recvOnce is one wait of at most recvTick: an answer's payload and IPv4 source, or nothing.
func (u *UDP) recvOnce() ([]byte, netip.Addr, error) {
	if u.closed.Load() {
		if !u.fdDone {
			u.fdDone = true
			_ = unix.Close(u.fd)
		}
		return nil, netip.Addr{}, net.ErrClosed
	}
	buf := make([]byte, 20+60+8+maxMessage)
	n, from, err := unix.Recvfrom(u.fd, buf, 0)
	if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
		return nil, netip.Addr{}, nil
	}
	if err != nil {
		return nil, netip.Addr{}, err
	}
	if ll, ok := from.(*unix.SockaddrLinklayer); ok && ll.Pkttype == unix.PACKET_OUTGOING {
		return nil, netip.Addr{}, nil
	}
	if p, ok := udpPayload(buf[:n]); ok {
		return append([]byte(nil), p...), netip.AddrFrom4([4]byte(buf[12:16])), nil
	}
	return nil, netip.Addr{}, nil
}

// udpPayload checks an IPv4 packet and gives the payload of UDP from 67 to 68.
func udpPayload(b []byte) ([]byte, bool) {
	if len(b) < 20 || b[0]>>4 != 4 {
		return nil, false
	}
	ihl := int(b[0]&0x0f) * 4
	total := int(binary.BigEndian.Uint16(b[2:4]))
	if ihl < 20 || total > len(b) || total < ihl+8 || b[9] != 17 || binary.BigEndian.Uint16(b[6:8])&0x3fff != 0 {
		return nil, false
	}
	u := b[ihl:total]
	ulen := int(binary.BigEndian.Uint16(u[4:6]))
	if binary.BigEndian.Uint16(u[0:2]) != 67 || binary.BigEndian.Uint16(u[2:4]) != 68 || ulen < 8 || ulen > len(u) {
		return nil, false
	}
	return u[8:ulen], true
}

// Close closes both sockets; a blocked Recv ends.
// Close marks the link closed and closes the sending socket; the packet socket is closed by the
// Recv that sees the mark (within recvTick), so its descriptor is never reused under a read.
func (u *UDP) Close() error {
	if u.closed.Swap(true) {
		return nil
	}
	return u.c.Close()
}
