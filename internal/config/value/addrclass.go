package value

import "net/netip"

// The one address classification of C-01 (KF-0317): every private/unicast check of a key goes
// through these functions, and a tree check (TestAddressChecksUseClassifier) refuses netip's
// classification methods anywhere else in C-01's packages. When C-05's shared classifier lands,
// these become calls into it.

// IsUnicastHost reports whether a is a unicast address a host may have (not unspecified, loopback, multicast,
// link-local or the limited broadcast).
func IsUnicastHost(a netip.Addr) bool {
	bcast := netip.AddrFrom4([4]byte{255, 255, 255, 255})
	return !(a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() || a == bcast)
}

// IsPrivateV4 reports whether a is an RFC 1918 IPv4 address.
func IsPrivateV4(a netip.Addr) bool { return a.Is4() && a.IsPrivate() }
