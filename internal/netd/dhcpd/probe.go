package dhcpd

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"net/netip"
	"slices"
	"time"

	"nmb/internal/clock"
)

// probeWaits are the three rounds of the probe: a DISCOVER at 0, 2 and 4 s, listening 8 s in all
// (brief N-05 4.4.2).
var probeWaits = []time.Duration{2 * time.Second, 2 * time.Second, 4 * time.Second}

var serverPort = netip.AddrPortFrom(netip.AddrFrom4([4]byte{255, 255, 255, 255}), 67)

// Probe asks on link whether a DHCP server other than self answers; the first foreign one ends
// it. An error (no socket, no send) is the caller's "unknown": it then does not serve.
func Probe(ctx context.Context, link string, mac [6]byte, self netip.Addr, clk clock.Clock) ([]netip.Addr, error) {
	c, err := Listen(link, 68)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer func() { stop(); _ = c.Close() }()
	var x [4]byte
	if _, err := rand.Read(x[:]); err != nil {
		return nil, err
	}
	xid := binary.BigEndian.Uint32(x[:])
	msg := discover(xid, mac)
	buf := make([]byte, maxMessage)
	for _, wait := range probeWaits {
		if _, err := c.WriteToUDPAddrPort(msg, serverPort); err != nil {
			return nil, err
		}
		_ = c.SetReadDeadline(clk.Wall().Add(wait))
		for {
			n, from, err := c.ReadFromUDPAddrPort(buf)
			if err != nil {
				break // the round's deadline (or the end of ctx)
			}
			if id, ok := foreignAnswer(buf[:n], from, xid, self); ok {
				return []netip.Addr{id}, nil
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, nil
}

// ProbeWaits are the probe's rounds (a copy): the packet-socket probe of dhcpc uses the same.
func ProbeWaits() []time.Duration { return slices.Clone(probeWaits) }

// DiscoverMsg is the probe's DISCOVER for xid and mac.
func DiscoverMsg(xid uint32, mac [6]byte) []byte { return discover(xid, mac) }

// ForeignAnswer is the server id of b when b answers xid and comes from a server other than self.
func ForeignAnswer(b []byte, from netip.AddrPort, xid uint32, self netip.Addr) (netip.Addr, bool) {
	return foreignAnswer(b, from, xid, self)
}

// foreignAnswer: a reply to our xid from a server that is not the box.
func foreignAnswer(b []byte, from netip.AddrPort, xid uint32, self netip.Addr) (netip.Addr, bool) {
	m, err := Parse(b)
	if err != nil || m.Op != 2 || m.XID != xid || (m.Type != Offer && m.Type != Ack && m.Type != Nak) {
		return netip.Addr{}, false
	}
	id := m.ServerID
	if !id.IsValid() {
		id = from.Addr().Unmap()
	}
	return id, id != self && from.Addr().Unmap() != self
}

// discover is a DISCOVER with the broadcast flag (the answer must reach port 68 by broadcast).
func discover(xid uint32, mac [6]byte) []byte {
	b := make([]byte, fixedLen, minReply)
	b[0], b[1], b[2] = 1, 1, 6
	binary.BigEndian.PutUint32(b[4:8], xid)
	binary.BigEndian.PutUint16(b[10:12], flagBcast)
	copy(b[28:34], mac[:])
	b = append(b, cookie[:]...)
	b = append(b, 53, 1, Discover, 55, 3, 1, 3, 6, 255)
	for len(b) < minReply {
		b = append(b, 0)
	}
	return b
}
