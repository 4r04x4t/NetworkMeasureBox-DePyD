//go:build !router

package upstream

import (
	"net"
	"net/netip"
	"slices"
)

// SkipSelf is the code for an upstream that is the box itself (brief N-12 4.5.7).
const SkipSelf = "upstream_is_self"

// OwnAddrs are the box's addresses on every link (net.InterfaceAddrs: no netlink socket).
func OwnAddrs() []netip.Addr {
	as, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr().Unmap())
		}
	}
	return out
}

// Usable splits candidates into the ones to use (port 53) and the ones skipped: the box's own
// addresses, loopback, link-local, unspecified and multicast are never an upstream.
func Usable(cands, own []netip.Addr) ([]netip.AddrPort, []State) {
	var use []netip.AddrPort
	var skip []State
	for _, a := range cands {
		a = a.Unmap()
		switch {
		case !a.IsValid() || a.IsUnspecified() || a.IsMulticast() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}):
			continue
		case a.IsLoopback() || a.IsLinkLocalUnicast() || slices.Contains(own, a):
			skip = append(skip, State{Addr: a.String(), State: "skipped", Skipped: SkipSelf})
		default:
			use = append(use, netip.AddrPortFrom(a, 53))
		}
	}
	return use, skip
}
