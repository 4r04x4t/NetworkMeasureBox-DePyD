package dhcpd

import (
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// Listen opens a UDP socket on port of link only (SO_BINDTODEVICE; no CAP_NET_RAW since Linux
// 5.7), with SO_BROADCAST for the replies to clients without an address. Ports 67 and 68 need
// CAP_NET_BIND_SERVICE.
func Listen(link string, port int) (*net.UDPConn, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.IPPROTO_UDP)
	if err != nil {
		return nil, fmt.Errorf("dhcp socket: %w", err)
	}
	err = setup(fd, link, port)
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "dhcp-"+link) // #nosec G115 -- a descriptor is not negative
	defer func() { _ = f.Close() }()
	c, err := net.FilePacketConn(f)
	if err != nil {
		return nil, err
	}
	u, ok := c.(*net.UDPConn)
	if !ok {
		_ = c.Close()
		return nil, fmt.Errorf("dhcp socket: not UDP")
	}
	return u, nil
}

func setup(fd int, link string, port int) error {
	for _, o := range []int{unix.SO_REUSEADDR, unix.SO_BROADCAST} {
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, o, 1); err != nil {
			return fmt.Errorf("dhcp socket option: %w", err)
		}
	}
	if err := unix.BindToDevice(fd, link); err != nil {
		return fmt.Errorf("dhcp bind to %s: %w", link, err)
	}
	if err := unix.Bind(fd, &unix.SockaddrInet4{Port: port}); err != nil {
		return fmt.Errorf("dhcp bind port %d: %w", port, err)
	}
	return nil
}
