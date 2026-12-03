//go:build !router

package svc

import (
	"context"
	"errors"
	"net/netip"

	"nmb/platform"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/wgnl"
)

// The NMB link (brief N-13 4.1).
const (
	LinkName  = "nmbwg0"
	LinkAlias = "nmb:wireguard"
	LinkKind  = "wireguard"
	// MTU is the link's MTU in this slice: wg-quick's value for a 1500 uplink. Following the
	// uplink's MTU (4.9) comes with the firewall inputs.
	MTU = 1420
)

// ErrForeign is the error of a link named nmbwg0 that NMB did not make: it is left alone.
var ErrForeign = errors.New("wg: a link of that name is not NMB's")

// Kernel is what the service needs of the platform (fakes in the unit tests).
type Kernel interface {
	// Find gives the index of NMB's link, 0 when there is none; a foreign link of the name
	// is ErrForeign.
	Find(ctx context.Context) (int32, error)
	Create(ctx context.Context) (int32, error)
	Delete(ctx context.Context, index int32) error
	// Setup puts the addresses on the link (an address already there is kept), sets the
	// MTU and brings the link up.
	Setup(ctx context.Context, index int32, addrs []netip.Prefix) error
	Configure(ctx context.Context, index int32, cfg wgnl.Config) error
	Device(ctx context.Context, index int32) (wgnl.Device, error)
}

// System is the real Kernel: rtnetlink and the wireguard generic netlink family.
type System struct {
	RT *rtnl.Backend
	WG *wgnl.Backend
}

// Find looks for nmbwg0 and checks its alias and kind.
func (s *System) Find(ctx context.Context) (int32, error) {
	l, err := s.RT.LinkByName(ctx, LinkName)
	if rtnl.IsNotFound(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if l.Alias != LinkAlias || l.Kind != LinkKind {
		return 0, ErrForeign
	}
	return l.Index, nil
}

// Create makes the link and gives its index.
func (s *System) Create(ctx context.Context) (int32, error) {
	if err := s.RT.LinkCreate(ctx, LinkKind, LinkName, LinkAlias); err != nil {
		return 0, err
	}
	return s.Find(ctx)
}

// Delete removes NMB's link.
func (s *System) Delete(ctx context.Context, index int32) error {
	return s.RT.LinkDeleteOwned(ctx, index, LinkKind)
}

// Setup adds the addresses, sets the MTU and the link up.
func (s *System) Setup(ctx context.Context, index int32, addrs []netip.Prefix) error {
	for _, p := range addrs {
		if err := s.RT.AddrAdd(ctx, index, p); err != nil && !isCode(err, "exists") {
			return err
		}
	}
	if err := s.RT.LinkSetMTU(ctx, index, MTU); err != nil {
		return err
	}
	return s.RT.LinkSetUp(ctx, index, true)
}

// Configure sends a device change.
func (s *System) Configure(ctx context.Context, index int32, cfg wgnl.Config) error {
	return s.WG.Configure(ctx, index, cfg)
}

// Device dumps the device.
func (s *System) Device(ctx context.Context, index int32) (wgnl.Device, error) {
	return s.WG.Device(ctx, index)
}

// Code is the platform error's code of err, "internal" for any other error.
func Code(err error) string {
	var pe *platform.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &pe) && pe.Code != "":
		return pe.Code
	case errors.Is(err, ErrForeign):
		return "foreign_link"
	}
	return "internal"
}

func isCode(err error, code string) bool { return Code(err) == code }
