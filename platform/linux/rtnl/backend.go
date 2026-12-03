package rtnl

import (
	"context"
	"sync"

	"golang.org/x/sys/unix"

	"nmb/platform"
	"nmb/platform/linux/nl"
)

// Backend is the rtnetlink backend of platform Net in the network namespace of the thread that
// opened it. Its methods may be called from several goroutines; requests go one at a time.
type Backend struct {
	c *nl.Conn

	mu   sync.Mutex
	last map[int32]Counters // previous counter read per link index (reset detection)
}

// Open opens the backend's request socket.
func Open() (*Backend, error) {
	c, err := nl.Dial(unix.NETLINK_ROUTE)
	if err != nil {
		return nil, err
	}
	return &Backend{c: c, last: map[int32]Counters{}}, nil
}

// Close closes the socket.
func (b *Backend) Close() error { return b.c.Close() }

// Stats are the request socket's drop counters.
func (b *Backend) Stats() nl.Stats { return b.c.Stats() }

// lostError is the platform error of a kernel message that cannot be decoded.
func lostError(op string, err error) error {
	return &platform.Error{Op: op, Object: "NETLINK_ROUTE", Code: nl.CodeLost, Reason: err.Error()}
}

// dump runs one dump and decodes each message of the type with dec.
func dump[T any](ctx context.Context, b *Backend, op string, typ uint16, body []byte, want uint16, dec func([]byte) (T, error)) ([]T, error) {
	msgs, err := b.c.Execute(ctx, op, nl.Message{Header: nl.Header{Type: typ, Flags: nl.FlagDump}, Data: body})
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(msgs))
	for _, m := range msgs {
		if m.Type != want {
			continue
		}
		v, err := dec(m.Data)
		if err != nil {
			return nil, lostError(op, err)
		}
		out = append(out, v)
	}
	return out, nil
}

// Links lists every link (F-04d 4.1.1).
func (b *Backend) Links(ctx context.Context) ([]Link, error) {
	return dump(ctx, b, "link list", unix.RTM_GETLINK, make([]byte, ifinfoLen), unix.RTM_NEWLINK, decodeLink)
}

// Link reads one link by index; a missing one is not_found.
func (b *Backend) Link(ctx context.Context, index int32) (Link, error) {
	body := ifinfo(0, index, 0, 0)
	msgs, err := b.c.Execute(ctx, "link get", nl.Message{Header: nl.Header{Type: unix.RTM_GETLINK}, Data: body})
	if err != nil {
		return Link{}, err
	}
	for _, m := range msgs {
		if m.Type == unix.RTM_NEWLINK {
			l, err := decodeLink(m.Data)
			if err != nil {
				return Link{}, lostError("link get", err)
			}
			return l, nil
		}
	}
	return Link{}, &platform.Error{Op: "link get", Object: "NETLINK_ROUTE", Code: nl.CodeLost, Reason: "no link in the answer"}
}

// Addrs lists the addresses of a family (afInet, afInet6, or 0 for both).
func (b *Backend) Addrs(ctx context.Context, family uint8) ([]Addr, error) {
	body := make([]byte, ifaddrLen)
	body[0] = family
	return dump(ctx, b, "address list", unix.RTM_GETADDR, body, unix.RTM_NEWADDR, decodeAddr)
}

// Routes lists the routes of one family and table; with strict checking on, the kernel sends
// only that table, so a large foreign table is never read (brief N-01 5.3). A table with no
// route does not exist in the kernel and reads as empty.
func (b *Backend) Routes(ctx context.Context, family uint8, table uint32) ([]Route, error) {
	body, err := nl.NewBuilder(order).Raw(rtmsg(family, 0, tableByte(table), 0, 0, 0)).Uint32(rtaTable, table).Done()
	if err != nil {
		return nil, lostError("route list", err)
	}
	rs, err := dump(ctx, b, "route list", unix.RTM_GETROUTE, body, unix.RTM_NEWROUTE, decodeRoute)
	if isCode(err, nl.CodeNotFound) {
		return nil, nil // a table that does not exist yet: the strict dump ends with ENOENT
	}
	if err != nil {
		return nil, err
	}
	out := rs[:0]
	for _, r := range rs { // a kernel without strict checking sends every table
		if r.Table == table {
			out = append(out, r)
		}
	}
	return out, nil
}

// KeptRoutes lists the routes of both families in main and 150-159.
func (b *Backend) KeptRoutes(ctx context.Context) ([]Route, error) {
	var all []Route
	for _, fam := range []uint8{afInet, afInet6} {
		for _, t := range keptTables() {
			rs, err := b.Routes(ctx, fam, t)
			if err != nil {
				return nil, err
			}
			all = append(all, rs...)
		}
	}
	return all, nil
}

func keptTables() []uint32 {
	t := []uint32{TableMain}
	for i := uint32(TablePolicyLo); i <= TablePolicyHi; i++ {
		t = append(t, i)
	}
	return t
}

// Rules lists the rules of both families.
func (b *Backend) Rules(ctx context.Context) ([]Rule, error) {
	var all []Rule
	for _, fam := range []uint8{afInet, afInet6} {
		body := make([]byte, ruleLen)
		body[0] = fam
		rs, err := dump(ctx, b, "rule list", unix.RTM_GETRULE, body, unix.RTM_NEWRULE, decodeRule)
		if err != nil {
			return nil, err
		}
		all = append(all, rs...)
	}
	return all, nil
}

// Read is one counter read of a link (F-04d 4.1.5).
type Read struct {
	Counters
	Reset bool // a counter is lower than at the previous read of this index
}

// Counters reads one link's counters; a link without IFLA_STATS64 is an error, never zeros
// (KF-0220).
func (b *Backend) Counters(ctx context.Context, index int32) (Read, error) {
	l, err := b.Link(ctx, index)
	if err != nil {
		return Read{}, err
	}
	if !l.HasStats {
		return Read{}, &platform.Error{Op: "counters", Object: l.Name, Code: nl.CodeUnsupported, Reason: "no IFLA_STATS64"}
	}
	return b.track(index, l.Stats), nil
}

func (b *Backend) track(index int32, c Counters) Read {
	b.mu.Lock()
	defer b.mu.Unlock()
	prev, ok := b.last[index]
	b.last[index] = c
	return Read{Counters: c, Reset: ok && lower(c, prev)}
}

func lower(c, p Counters) bool {
	return c.RxBytes < p.RxBytes || c.TxBytes < p.TxBytes || c.RxPackets < p.RxPackets || c.TxPackets < p.TxPackets ||
		c.RxErrors < p.RxErrors || c.TxErrors < p.TxErrors || c.RxDropped < p.RxDropped || c.TxDropped < p.TxDropped
}
