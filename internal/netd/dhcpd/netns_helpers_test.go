package dhcpd

import (
	"encoding/binary"
	"fmt"
	"net"
	"time"

	"golang.org/x/sys/unix"
)

// raw is a client message as bytes (request() parsed it; build it again for the wire).
func raw(m Msg) []byte {
	b := discover(m.XID, m.CHAddr)
	binary.BigEndian.PutUint16(b[10:12], flagBcast)
	o := []byte{53, 1, m.Type}
	if m.ReqIP.IsValid() {
		o = opt4(o, 50, m.ReqIP)
	}
	if m.ServerID.IsValid() {
		o = opt4(o, 54, m.ServerID)
	}
	return append(append(b[:240], o...), 255)
}

func exchange(c *client, m Msg) (Msg, error) {
	if err := unix.Sendto(c.fd, ipUDP(raw(m)), 0, c.to); err != nil {
		return Msg{}, err
	}
	tv := unix.NsecToTimeval(int64(3 * time.Second))
	if err := unix.SetsockoptTimeval(c.fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err != nil {
		return Msg{}, err
	}
	buf := make([]byte, maxMessage+28)
	for {
		n, _, err := unix.Recvfrom(c.fd, buf, 0)
		if err != nil {
			return Msg{}, err
		}
		if n < 28 || buf[9] != 17 || binary.BigEndian.Uint16(buf[22:24]) != 68 {
			continue
		}
		if r, err := Parse(buf[28:n]); err == nil && r.Op == 2 && r.XID == m.XID {
			return r, nil
		}
	}
}

// client is a DHCP client without an address: a packet socket on its link, as real clients use.
type client struct {
	fd int
	to *unix.SockaddrLinklayer
}

// newClient opens the packet socket on link: IPv4 frames in, IPv4 from 0.0.0.0 to
// 255.255.255.255 out (the kernel adds the Ethernet header).
func newClient(link string) (*client, error) {
	ifi, err := net.InterfaceByName(link)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0x0008) // htons(ETH_P_IP)
	if err != nil {
		return nil, err
	}
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: 0x0008, Ifindex: ifi.Index}); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return &client{fd: fd, to: &unix.SockaddrLinklayer{Protocol: 0x0008, Ifindex: ifi.Index, Halen: 6, Addr: [8]byte{255, 255, 255, 255, 255, 255}}}, nil
}

func ipUDP(p []byte) []byte {
	h := make([]byte, 28, 28+len(p))
	h[0], h[8], h[9] = 0x45, 64, 17
	binary.BigEndian.PutUint16(h[2:4], uint16(28+len(p))) // #nosec G115 -- a DHCP message is small
	copy(h[16:20], []byte{255, 255, 255, 255})
	var sum uint32
	for i := 0; i < 20; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(h[i : i+2]))
	}
	for sum > 0xffff {
		sum = sum&0xffff + sum>>16
	}
	binary.BigEndian.PutUint16(h[10:12], ^uint16(sum))
	binary.BigEndian.PutUint16(h[20:22], 68)
	binary.BigEndian.PutUint16(h[22:24], 67)
	binary.BigEndian.PutUint16(h[24:26], uint16(8+len(p))) // #nosec G115 -- a DHCP message is small
	return append(h, p...)
}

func errorf(step string, m Msg, err error) error { return fmt.Errorf("%s: %+v %v", step, m, err) }
