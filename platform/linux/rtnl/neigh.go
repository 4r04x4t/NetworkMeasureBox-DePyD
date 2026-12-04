package rtnl

import (
	"context"
	"fmt"
	"net/netip"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nl"
)

// struct ndmsg and its attributes (linux/neighbour.h).
const (
	ndmsgLen = 12
	ndaDst   = 1
	ndaLL    = 2
)

// Neighbour states (NUD_*).
const (
	NudIncomplete = 0x01
	NudReachable  = 0x02
	NudStale      = 0x04
	NudDelay      = 0x08
	NudProbe      = 0x10
	NudFailed     = 0x20
	NudNoARP      = 0x40
	NudPermanent  = 0x80
)

// Neigh is one entry of the kernel's neighbour table (ARP or NDP).
type Neigh struct {
	Link  int32
	IP    netip.Addr
	MAC   [6]byte
	HasLL bool // the entry carries an Ethernet hardware address
	State uint16
}

// Seen is true for an entry whose hardware address answered at some time (not incomplete or
// failed, not a no-ARP or multicast entry).
func (n Neigh) Seen() bool {
	return n.HasLL && n.State&(NudReachable|NudStale|NudDelay|NudProbe|NudPermanent) != 0
}

// Neighbours lists the neighbour table of a family (afInet, afInet6, or 0 for both).
func (b *Backend) Neighbours(ctx context.Context, family uint8) ([]Neigh, error) {
	body := make([]byte, ndmsgLen)
	body[0] = family
	return dump(ctx, b, "neighbour list", unix.RTM_GETNEIGH, body, unix.RTM_NEWNEIGH, decodeNeigh)
}

func decodeNeigh(data []byte) (Neigh, error) {
	if len(data) < ndmsgLen {
		return Neigh{}, fmt.Errorf("%w: ndmsg of %d bytes", nl.ErrMalformed, len(data))
	}
	fam := data[0]
	n := Neigh{Link: i32(data[4:]), State: order.Uint16(data[8:])}
	attrs, err := nl.ParseAttrs(order, data[ndmsgLen:])
	if err != nil {
		return Neigh{}, err
	}
	dst, ok := nl.Find(attrs, ndaDst)
	if !ok {
		return Neigh{}, fmt.Errorf("%w: neighbour without NDA_DST", nl.ErrMalformed)
	}
	if n.IP, err = ipOf(fam, dst); err != nil {
		return Neigh{}, err
	}
	if ll, ok := nl.Find(attrs, ndaLL); ok && len(ll.Data) == len(n.MAC) {
		copy(n.MAC[:], ll.Data)
		n.HasLL = true
	}
	return n, nil
}
