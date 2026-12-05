//go:build !router

package nl80211

import (
	"context"
	"encoding/binary"

	"golang.org/x/sys/unix"

	"nmb/platform"
	"nmb/platform/linux/nl"
)

// Backend holds one NETLINK_GENERIC socket in the opener's network namespace.
type Backend struct {
	c      *nl.Conn
	family uint16
}

// Open dials and resolves the family; a kernel without cfg80211 is the error not_found (no
// Wi-Fi on this box, which the caller shows as such).
func Open(ctx context.Context) (*Backend, error) {
	c, err := nl.Dial(unix.NETLINK_GENERIC)
	if err != nil {
		return nil, err
	}
	f, err := c.FamilyByName(ctx, familyName)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return &Backend{c: c, family: f.ID}, nil
}

// Close closes the socket.
func (b *Backend) Close() error { return b.c.Close() }

func (b *Backend) dump(ctx context.Context, op string, cmd uint8, index int32) ([]nl.Message, error) {
	bl := nl.NewBuilder(binary.NativeEndian).Raw(nl.GenlHeader(cmd, genlVersion))
	if index > 0 {
		bl.Uint32(attrIfindex, uint32(index)) // #nosec G115 -- checked > 0
	}
	body, err := bl.Done()
	if err != nil {
		return nil, &platform.Error{Op: op, Object: "NETLINK_GENERIC", Code: nl.CodeInternal, Reason: err.Error()}
	}
	return b.c.Execute(ctx, op, nl.Message{Header: nl.Header{Type: b.family, Flags: nl.FlagDump}, Data: body})
}

func lost(op string, err error) error {
	return &platform.Error{Op: op, Object: "NETLINK_GENERIC", Code: nl.CodeLost, Reason: err.Error()}
}

// Interfaces lists the wireless interfaces.
func (b *Backend) Interfaces(ctx context.Context) ([]Iface, error) {
	const op = "nl80211 get interface"
	msgs, err := b.dump(ctx, op, cmdGetInterface, 0)
	if err != nil {
		return nil, err
	}
	x, err := decodeIfaces(msgs, b.family)
	if err != nil {
		return nil, lost(op, err)
	}
	return x, nil
}

// Link reads a station interface's link to its access point.
func (b *Backend) Link(ctx context.Context, index int32) (Link, error) {
	const op = "nl80211 get station"
	if index <= 0 {
		return Link{}, &platform.Error{Op: op, Object: "NETLINK_GENERIC", Code: "invalid", Reason: "link index"}
	}
	msgs, err := b.dump(ctx, op, cmdGetStation, index)
	if err != nil {
		return Link{}, err
	}
	l, err := decodeStation(msgs, b.family)
	if err != nil {
		return Link{}, lost(op, err)
	}
	return l, nil
}

// Scan reads the scan results the kernel holds for the interface; it starts no scan.
func (b *Backend) Scan(ctx context.Context, index int32) ([]BSS, error) {
	const op = "nl80211 get scan"
	if index <= 0 {
		return nil, &platform.Error{Op: op, Object: "NETLINK_GENERIC", Code: "invalid", Reason: "link index"}
	}
	msgs, err := b.dump(ctx, op, cmdGetScan, index)
	if err != nil {
		return nil, err
	}
	s, err := decodeScan(msgs, b.family)
	if err != nil {
		return nil, lost(op, err)
	}
	return s, nil
}
