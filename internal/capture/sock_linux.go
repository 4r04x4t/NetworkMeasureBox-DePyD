//go:build !router && linux

package capture

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"

	"golang.org/x/sys/unix"
)

// readWait is the socket's receive timeout: the loop looks at its deadline and a stop request at
// least this often.
const readWait = 200_000 // µs

// htons turns a host value into the value whose bytes in memory are its network order, as
// sockaddr_ll and socket(2) want it (packet(7)).
func htons(v uint16) uint16 {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	return binary.NativeEndian.Uint16(b[:])
}

// ntohs is the inverse.
func ntohs(v uint16) uint16 { return htons(v) }

// packetSource is an AF_PACKET datagram socket (the kernel takes the link header off and gives
// its fields in the address) bound to one link. Opening it needs CAP_NET_RAW.
type packetSource struct{ fd int }

// OpenPacket opens the socket on the named link.
func OpenPacket(iface string) (Source, error) {
	ifi, err := net.InterfaceByName(iface)
	if err != nil {
		return nil, fmt.Errorf("capture: link %q: %w", iface, err)
	}
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, int(htons(unix.ETH_P_ALL)))
	if err != nil {
		return nil, fmt.Errorf("capture: packet socket: %w", err)
	}
	tv := unix.Timeval{Usec: readWait}
	if err = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err == nil {
		err = unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_ALL), Ifindex: ifi.Index})
	}
	if err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("capture: bind %q: %w", iface, err)
	}
	return &packetSource{fd: fd}, nil
}

func (s *packetSource) Read(buf []byte) (int, Meta, error) {
	n, from, err := unix.Recvfrom(s.fd, buf, unix.MSG_TRUNC)
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
		return 0, Meta{}, ErrTimeout
	}
	if err != nil {
		return 0, Meta{}, err
	}
	m := Meta{Orig: n}
	if ll, ok := from.(*unix.SockaddrLinklayer); ok {
		m.PktType, m.HAType, m.Ether = ll.Pkttype, ll.Hatype, ntohs(ll.Protocol)
		m.Addr = append([]byte(nil), ll.Addr[:min(int(ll.Halen), len(ll.Addr))]...)
	}
	return min(n, len(buf)), m, nil
}

func (s *packetSource) Close() error { return unix.Close(s.fd) }
