//go:build !router

// Package proxy is the box's optional forward proxy (brief N-11p): HTTP CONNECT only, to an
// allowed port (443 unless the owner adds more), with Basic credentials checked against a stored
// hash, on the owner's networks only. It never forwards plain HTTP (the credentials would reach
// the site) and never connects to the box itself or a non-global address (no door into the LAN).
package proxy

import "net/netip"

// refused are the ranges that are not the global internet (besides what netip already names).
var refused = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT (and Tailscale)
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, broadcast
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("100::/64"),        // discard
	netip.MustParsePrefix("2001::/23"),       // IETF protocol assignments (Teredo, ORCHID…)
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2002::/16"),       // 6to4 (embeds any IPv4 address)
	netip.MustParsePrefix("fc00::/7"),        // ULA
}

// Allowed reports whether a resolved target may be dialled: a global unicast address that is
// none of the box's own and in no refused range. IPv4-mapped IPv6 is judged as IPv4.
func Allowed(a netip.Addr, own []netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.Zone() != "" || !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() ||
		a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	for _, p := range refused {
		if p.Contains(a) {
			return false
		}
	}
	for _, o := range own {
		if o.Unmap() == a {
			return false
		}
	}
	return true
}
