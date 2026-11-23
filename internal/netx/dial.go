package netx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
)

// ErrBadAddress is the error of an address that is not an IP literal with a port a dial may use.
var ErrBadAddress = errors.New("netx: not a usable address")

// ErrBadNetwork is the error of a network that is not one of the dialer's.
var ErrBadNetwork = errors.New("netx: network not supported")

// Dialer makes the outbound sockets of the speed engines. Link "" leaves the socket unbound (the
// kernel's routing decides); any other value pins every socket to that link with SO_BINDTODEVICE,
// set once on the fresh socket before connect or bind (no re-binding, so no CAP_NET_RAW: brief
// SPD-1 R12). The zero value is an unbound dialer with Go's default keep-alive.
type Dialer struct {
	Link string
	// bind sets SO_BINDTODEVICE on a raw descriptor; nil: the system call (tests count it).
	bind func(fd int, link string) error
}

// Pinned returns a dialer bound to link, or ErrBadLink.
func Pinned(link string) (Dialer, error) {
	if err := checkLink(link); err != nil {
		return Dialer{}, err
	}
	return Dialer{Link: link}, nil
}

// DialContext connects a TCP socket to addr ("ip:port", an IP literal; "[v6]:port" for IPv6). network is
// tcp, tcp4 or tcp6; the family of addr must agree with it. ctx bounds the connect.
func (d Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	ap, err := checkAddr(network, addr, "tcp")
	if err != nil {
		return nil, err
	}
	nd, err := d.netDialer()
	if err != nil {
		return nil, err
	}
	c, err := nd.DialContext(ctx, network, ap.String())
	if err != nil {
		return nil, fmt.Errorf("netx: dial %s: %w", network, err)
	}
	return c, nil
}

// DialUDP makes a connected UDP socket to addr (the rules of DialContext; network udp, udp4 or udp6).
// Its Read and Write are read(2) and write(2).
func (d Dialer) DialUDP(ctx context.Context, network, addr string) (*net.UDPConn, error) {
	ap, err := checkAddr(network, addr, "udp")
	if err != nil {
		return nil, err
	}
	nd, err := d.netDialer()
	if err != nil {
		return nil, err
	}
	c, err := nd.DialContext(ctx, network, ap.String())
	if err != nil {
		return nil, fmt.Errorf("netx: dial %s: %w", network, err)
	}
	uc, ok := c.(*net.UDPConn)
	if !ok {
		_ = c.Close()
		return nil, fmt.Errorf("netx: dial %s: not a UDP socket", network)
	}
	return uc, nil
}

// ListenUDP makes an unconnected UDP socket on the wildcard address and a port the kernel picks,
// pinned like the dialer's sockets: for WriteTo (sendto), ReadFrom (recvfrom) and ReadMsgUDP
// (recvmsg). network is udp4 or udp6 (a wildcard of both families is not wanted).
func (d Dialer) ListenUDP(ctx context.Context, network string) (*net.UDPConn, error) {
	var local string
	switch network {
	case "udp4":
		local = "0.0.0.0:0"
	case "udp6":
		local = "[::]:0"
	default:
		return nil, fmt.Errorf("%w: %q", ErrBadNetwork, network)
	}
	if d.Link != "" {
		if err := checkLink(d.Link); err != nil {
			return nil, err
		}
	}
	lc := net.ListenConfig{Control: d.control()}
	pc, err := lc.ListenPacket(ctx, network, local)
	if err != nil {
		return nil, fmt.Errorf("netx: listen %s: %w", network, err)
	}
	uc, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, fmt.Errorf("netx: listen %s: not a UDP socket", network)
	}
	return uc, nil
}

// netDialer is the net.Dialer of d; the link name is checked once more (a Dialer literal can
// carry any text).
func (d Dialer) netDialer() (*net.Dialer, error) {
	if d.Link != "" {
		if err := checkLink(d.Link); err != nil {
			return nil, err
		}
	}
	return &net.Dialer{Control: d.control()}, nil
}

// control is the hook that runs on the fresh socket before connect or bind: nil when unbound.
func (d Dialer) control() func(network, address string, c syscall.RawConn) error {
	if d.Link == "" {
		return nil
	}
	link, bind := d.Link, d.bind
	if bind == nil {
		bind = bindToDevice
	}
	return func(_, _ string, c syscall.RawConn) error {
		var berr error
		if err := c.Control(func(fd uintptr) { berr = bind(int(fd), link) }); err != nil { // #nosec G115 -- a descriptor fits int
			return err
		}
		if berr != nil {
			return fmt.Errorf("netx: bind to link %q: %w", link, berr)
		}
		return nil
	}
}

// checkAddr parses addr as an IP literal with a port and checks it against network, whose
// protocol must be proto ("tcp" or "udp"). A zone, port 0, an unspecified, multicast or
// IPv4-mapped address and a family that the network excludes are refused.
func checkAddr(network, addr, proto string) (netip.AddrPort, error) {
	fam, ok := families()[network]
	if !ok || network[:3] != proto {
		return netip.AddrPort{}, fmt.Errorf("%w: %q", ErrBadNetwork, network)
	}
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("%w: %v", ErrBadAddress, err)
	}
	ip := ap.Addr()
	switch {
	case ip.Zone() != "", ap.Port() == 0, ip.IsUnspecified(), ip.IsMulticast(), ip.Is4In6():
		return netip.AddrPort{}, fmt.Errorf("%w: %s", ErrBadAddress, ap)
	case fam == 4 && !ip.Is4(), fam == 6 && !ip.Is6():
		return netip.AddrPort{}, fmt.Errorf("%w: %s is not of %s", ErrBadAddress, ap, network)
	}
	return ap, nil
}

// families: the networks and the family each allows (0: both).
func families() map[string]int {
	return map[string]int{"tcp": 0, "tcp4": 4, "tcp6": 6, "udp": 0, "udp4": 4, "udp6": 6}
}
