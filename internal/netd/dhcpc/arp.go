package dhcpc

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/clock"
)

// RFC 5227 2.1.1 times: a random wait up to probeWait, probeNum probes probeMin..probeMax apart,
// then announceWait for late answers.
const (
	probeWait    = time.Second
	probeNum     = 3
	probeMin     = time.Second
	announceWait = 2 * time.Second
	arpPoll      = 100 * time.Millisecond
)

// ARPProber is the address probe on one link: ARP probes (sender address 0.0.0.0) on a packet
// socket of the link for ARP only (CAP_NET_RAW). A reply or a probe of another host for the
// address is a conflict. Nothing is sent when the address is used (no announcement): the kernel
// answers for it once it is set.
func ARPProber(link string, mac [6]byte, clk clock.Clock) Prober {
	return func(ctx context.Context, addr netip.Addr) (bool, error) {
		ifi, err := net.InterfaceByName(link)
		if err != nil || !addr.Is4() {
			return false, fmt.Errorf("arp probe: %v", err)
		}
		fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, int(htons(unix.ETH_P_ARP)))
		if err != nil {
			return false, fmt.Errorf("arp socket: %w", err)
		}
		defer func() { _ = unix.Close(fd) }()
		tv := unix.NsecToTimeval(int64(arpPoll))
		if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err != nil {
			return false, err
		}
		if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_ARP), Ifindex: ifi.Index}); err != nil {
			return false, err
		}
		p := arpProbe{fd: fd, ifi: ifi.Index, mac: mac, addr: addr.As4(), clk: clk}
		return p.run(ctx)
	}
}

type arpProbe struct {
	fd   int
	ifi  int
	mac  [6]byte
	addr [4]byte
	clk  clock.Clock
}

func (p arpProbe) run(ctx context.Context) (bool, error) {
	if hit, err := p.listen(ctx, jitter(probeWait)); hit || err != nil {
		return hit, err
	}
	for i := range probeNum {
		if err := p.send(); err != nil {
			return false, err
		}
		wait := probeMin + jitter(probeMin)
		if i == probeNum-1 {
			wait = announceWait
		}
		if hit, err := p.listen(ctx, wait); hit || err != nil {
			return hit, err
		}
	}
	return false, nil
}

// listen reads ARP for d; true when another host claims or probes the address.
func (p arpProbe) listen(ctx context.Context, d time.Duration) (bool, error) {
	end := p.clk.Mono().Add(d)
	buf := make([]byte, 64)
	for p.clk.Mono().Sub(end) < 0 {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		n, _, err := unix.Recvfrom(p.fd, buf, 0)
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false, err
		}
		if conflict(buf[:n], p.mac, p.addr) {
			return true, nil
		}
	}
	return false, nil
}

// conflict: an Ethernet/IPv4 ARP message from another MAC whose sender address is addr, or a
// probe (sender 0.0.0.0) for addr (RFC 5227 2.1.1).
func conflict(b []byte, own [6]byte, addr [4]byte) bool {
	if len(b) < 28 || binary.BigEndian.Uint16(b[0:2]) != 1 || binary.BigEndian.Uint16(b[2:4]) != 0x0800 || b[4] != 6 || b[5] != 4 {
		return false
	}
	sha, spa, tpa := [6]byte(b[8:14]), [4]byte(b[14:18]), [4]byte(b[24:28])
	if sha == own {
		return false
	}
	op := binary.BigEndian.Uint16(b[6:8])
	return spa == addr || op == 1 && spa == [4]byte{} && tpa == addr
}

func (p arpProbe) send() error {
	b := make([]byte, 28)
	binary.BigEndian.PutUint16(b[0:], 1)
	binary.BigEndian.PutUint16(b[2:], 0x0800)
	b[4], b[5] = 6, 4
	binary.BigEndian.PutUint16(b[6:], 1)
	copy(b[8:14], p.mac[:])
	copy(b[24:28], p.addr[:])
	ll := &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_ARP), Ifindex: p.ifi, Halen: 6, Addr: [8]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}}
	return unix.Sendto(p.fd, b, 0, ll)
}

// jitter is a random duration in [0, d).
func jitter(d time.Duration) time.Duration {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return time.Duration(binary.BigEndian.Uint64(b[:]) % uint64(d)) // #nosec G115 -- d > 0
}
