//go:build !router

package svc

import (
	"net/netip"
	"slices"

	absvc "nmb/internal/adblock/svc"
)

// The box as the VPN's resolver (package SEC-FLOOD2): while nmb-netd publishes this VPN's link
// in the DNS forwarder's LAN file (router mode with the WireGuard link up), a new client profile
// names the box's VPN address as its first DNS server, before the owner's list, so the clients
// get the blocker's answers through the tunnel; the owner's servers stay as the fallback.

// forwarderOnVPN is the forwarder's address on the VPN link from the LAN file (ok false: none).
func forwarderOnVPN(path string, subnet netip.Prefix) (netip.Addr, bool) {
	l, ok := absvc.ReadLAN(path)
	if !ok {
		return netip.Addr{}, false
	}
	for _, sg := range l.ExtraSegments() {
		p, err := netip.ParsePrefix(sg.Addr)
		if sg.Link == LinkName && err == nil && p.Addr().Is4() && subnet.Contains(p.Addr()) {
			return p.Addr(), true
		}
	}
	return netip.Addr{}, false
}

// profileDNS is a new profile's DNS list.
func (s *Service) profileDNS(set Settings) []netip.Addr {
	if s.LANFile == "" {
		return set.DNS
	}
	a, ok := forwarderOnVPN(s.LANFile, set.Subnet4.Masked())
	if !ok || slices.Contains(set.DNS, a) {
		return set.DNS
	}
	return append([]netip.Addr{a}, set.DNS...)
}
