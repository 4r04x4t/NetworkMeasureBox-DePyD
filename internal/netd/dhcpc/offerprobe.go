package dhcpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"

	"golang.org/x/sys/unix"

	"nmb/internal/clock"
	"nmb/internal/netd/dhcpd"
)

// OfferProbe asks on link whether a DHCP server other than self answers (MODE-AUTO, package
// OPENS-1): the DISCOVER goes out and the OFFER comes in on the link's packet socket (Open), so a
// WAN port without an IPv4 address hears its router; on the IP path the kernel's reverse-path
// check drops the answer. Needs CAP_NET_RAW (AF_PACKET) and CAP_NET_BIND_SERVICE (UDP 68), both
// in nmb-netd's unit. It only sends the DISCOVER: it never requests, accepts or answers anything.
// It is bounded by dhcpd.ProbeWaits (8 s) and by ctx; an error is the caller's "unknown".
func OfferProbe(ctx context.Context, link string, mac [6]byte, self netip.Addr, clk clock.Clock) (bool, error) {
	u, err := Open(link)
	if err != nil {
		return false, fmt.Errorf("offer probe: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = u.Close() })
	defer func() {
		stop()
		_ = u.Close()
		if !u.fdDone {
			_ = unix.Close(u.fd)
		}
	}()
	xid := newXID()
	msg := dhcpd.DiscoverMsg(xid, mac)
	for _, wait := range dhcpd.ProbeWaits() {
		if err := u.Send(msg, limited); err != nil {
			return false, fmt.Errorf("offer probe send: %w", err)
		}
		if got, err := u.awaitOffer(clk, clk.Mono().Add(wait), xid, self); got || err != nil {
			return got, err
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
	}
	return false, nil
}

// awaitOffer reads answers until end; true at the first foreign answer to xid. A closed socket
// (the end of ctx) ends the round without an answer.
func (u *UDP) awaitOffer(clk clock.Clock, end clock.Mono, xid uint32, self netip.Addr) (bool, error) {
	for clk.Mono().Sub(end) < 0 {
		p, src, err := u.recvOnce()
		if errors.Is(err, net.ErrClosed) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("offer probe read: %w", err)
		}
		if p == nil {
			continue
		}
		if _, ok := dhcpd.ForeignAnswer(p, netip.AddrPortFrom(src, 67), xid, self); ok {
			return true, nil
		}
	}
	return false, nil
}
