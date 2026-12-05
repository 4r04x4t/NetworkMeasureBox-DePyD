//go:build !router

package netdsvc

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/clock"
	"nmb/internal/landev"
)

// The passive mDNS listener of the device list (package G2b, OPENS-1 item 4): one UDP socket on
// port 5353 per served LAN link (router mode's segments from the published LAN file; bound to the
// link, CAP_NET_RAW), joined to 224.0.0.251. It reads answers into the bounded name cache and
// never sends: no query, no answer, no reflection between links. In standalone mode the
// measuring link is an untrusted uplink whose input stays closed, so nothing is heard there.
const (
	mdnsPort   = 5353
	mdnsEvery  = 30 * time.Second // the served links are looked at this often
	mdnsBuffer = 9000             // RFC 6762 17: a packet up to the link's jumbo size
)

var mdnsGroup = [4]byte{224, 0, 0, 251}

// MDNS keeps one listener per served LAN link.
type MDNS struct {
	Links func() []string // the served LAN links now
	Cache *landev.MDNSCache
	Clock clock.Clock
	Open  func(link string) (net.PacketConn, error) // listenMDNS; a fake in tests

	open map[string]context.CancelFunc
}

// Run follows the served links until ctx ends.
func (m *MDNS) Run(ctx context.Context) {
	m.open = map[string]context.CancelFunc{}
	defer func() {
		for _, stop := range m.open {
			stop()
		}
	}()
	for {
		m.reconcile(ctx)
		if m.Clock.Sleep(ctx, mdnsEvery) != nil {
			return
		}
	}
}

// reconcile starts a listener on each new served link and stops the ones no longer served.
func (m *MDNS) reconcile(ctx context.Context) {
	want := m.Links()
	for l, stop := range m.open {
		if !slices.Contains(want, l) {
			stop()
			delete(m.open, l)
		}
	}
	for _, l := range want {
		if _, ok := m.open[l]; ok {
			continue
		}
		c, err := m.Open(l)
		if err != nil {
			continue // tried again at the next look
		}
		lctx, stop := context.WithCancel(ctx)
		m.open[l] = stop
		go m.read(lctx, c)
	}
}

// read takes the answers of one link until ctx ends.
func (m *MDNS) read(ctx context.Context, c net.PacketConn) {
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer func() { stop(); _ = c.Close() }()
	buf := make([]byte, mdnsBuffer)
	for {
		n, from, err := c.ReadFrom(buf)
		if err != nil {
			return
		}
		ua, ok := from.(*net.UDPAddr)
		if !ok || ua.Port != mdnsPort {
			continue // RFC 6762 6: answers come from port 5353
		}
		if src, ok := netip.AddrFromSlice(ua.IP); ok {
			m.Cache.Put(landev.ParseMDNS(buf[:n], src.Unmap()), m.Clock.Mono())
		}
	}
}

// listenMDNS opens the link's listening socket: port 5353 shared with a system responder
// (SO_REUSEADDR, SO_REUSEPORT), bound to the link, the group joined on it, no loopback.
func listenMDNS(link string) (net.PacketConn, error) {
	ifi, err := net.InterfaceByName(link)
	if err != nil {
		return nil, err
	}
	var serr error
	lc := net.ListenConfig{Control: func(_, _ string, rc syscall.RawConn) error {
		err := rc.Control(func(fd uintptr) { serr = mdnsSockopts(int(fd), link, ifi.Index) }) // #nosec G115 -- a descriptor
		if err != nil {
			return err
		}
		return serr
	}}
	c, err := lc.ListenPacket(context.Background(), "udp4", fmt.Sprintf("0.0.0.0:%d", mdnsPort))
	if err != nil {
		return nil, fmt.Errorf("mdns %s: %w", link, err)
	}
	return c, nil
}

func mdnsSockopts(fd int, link string, index int) error {
	for _, o := range []int{unix.SO_REUSEADDR, unix.SO_REUSEPORT} {
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, o, 1); err != nil {
			return err
		}
	}
	if err := unix.BindToDevice(fd, link); err != nil {
		return err
	}
	if err := unix.SetsockoptInt(fd, unix.IPPROTO_IP, unix.IP_MULTICAST_LOOP, 0); err != nil {
		return err
	}
	return unix.SetsockoptIPMreqn(fd, unix.IPPROTO_IP, unix.IP_ADD_MEMBERSHIP, &unix.IPMreqn{Multiaddr: mdnsGroup, Ifindex: int32(index)}) // #nosec G115 -- an ifindex
}
