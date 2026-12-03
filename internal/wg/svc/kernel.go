//go:build !router

package svc

import (
	"context"
	"errors"
	"net/netip"
	"syscall"

	"nmb/platform"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/wgnl"
)

// The NMB link (brief N-13 4.1).
const (
	LinkName  = "nmbwg0"
	LinkAlias = "nmb:wireguard"
	LinkKind  = "wireguard"
	// MTU is the link's MTU when no uplink is known: wg-quick's value for a 1500 uplink, and
	// the most the link gets (brief N-13 4.9, N13-R6).
	MTU = 1420
	// MinMTU is IPv6's minimum; overhead is WireGuard's over IPv6 (wg-quick's 80).
	MinMTU   = 1280
	overhead = 80
)

// MTUFor is the link's MTU for an uplink of mtu (0: no uplink known): mtu − 80 within
// MinMTU..MTU, so a PPPoE uplink of 1492 gives 1412.
func MTUFor(uplink uint32) uint32 {
	if uplink == 0 {
		return MTU
	}
	return min(max(uplink, MinMTU+overhead)-overhead, MTU)
}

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
	Setup(ctx context.Context, index int32, addrs []netip.Prefix, mtu uint32) error
	// UplinkMTU is the MTU of the default route's link (IPv4 first, then IPv6; the lowest
	// metric), 0 when there is none; LinkMTU is the MTU of NMB's link; SetMTU changes it.
	UplinkMTU(ctx context.Context) (uint32, error)
	LinkMTU(ctx context.Context, index int32) (uint32, error)
	SetMTU(ctx context.Context, index int32, mtu uint32) error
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
func (s *System) Setup(ctx context.Context, index int32, addrs []netip.Prefix, mtu uint32) error {
	for _, p := range addrs {
		if err := s.RT.AddrAdd(ctx, index, p); err != nil && !isCode(err, "exists") {
			return err
		}
	}
	if err := s.RT.LinkSetMTU(ctx, index, mtu); err != nil {
		return err
	}
	return s.RT.LinkSetUp(ctx, index, true)
}

// UplinkMTU reads the main table's default routes; NMB's own link never counts.
func (s *System) UplinkMTU(ctx context.Context) (uint32, error) {
	for _, fam := range []uint8{syscall.AF_INET, syscall.AF_INET6} {
		routes, err := s.RT.Routes(ctx, fam, rtnl.TableMain)
		if err != nil {
			return 0, err
		}
		if idx := defaultLink(routes); idx != 0 {
			l, err := s.RT.Link(ctx, idx)
			if err != nil {
				return 0, err
			}
			if l.Name != LinkName {
				return l.MTU, nil
			}
		}
	}
	return 0, nil
}

// defaultLink is the link of the default route of the lowest metric (a multipath route: its
// first hop), 0 for none.
func defaultLink(routes []rtnl.Route) int32 {
	var best int32
	var metric uint32
	for _, r := range routes {
		link := r.Link
		if len(r.Hops) > 0 {
			link = r.Hops[0].Link
		}
		if r.Default() && link != 0 && (best == 0 || r.Metric < metric) {
			best, metric = link, r.Metric
		}
	}
	return best
}

// LinkMTU reads NMB's link's MTU.
func (s *System) LinkMTU(ctx context.Context, index int32) (uint32, error) {
	l, err := s.RT.Link(ctx, index)
	return l.MTU, err
}

// SetMTU sets NMB's link's MTU.
func (s *System) SetMTU(ctx context.Context, index int32, mtu uint32) error {
	return s.RT.LinkSetMTU(ctx, index, mtu)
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
