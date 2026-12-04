//go:build !router

package iperfsrv

import (
	"net"
	"net/netip"
)

// LANPeer reports whether a peer may test against the box: the box itself (loopback), or an
// address of a private (RFC 1918, ULA) or link-local network that one of the box's own
// addresses is on (local). A public address is refused even on a directly connected network
// (a box with a public address straight from the line), and so is any routed private address.
func LANPeer(peer netip.Addr, local []netip.Prefix) bool {
	a := peer.Unmap().WithZone("")
	switch {
	case !a.IsValid() || a.IsUnspecified() || a.IsMulticast():
		return false
	case a.IsLoopback():
		return true
	case !a.IsPrivate() && !a.IsLinkLocalUnicast():
		return false
	}
	for _, p := range local {
		if p.IsValid() && p.Addr().Is4() == a.Is4() && p.Masked().Contains(a) {
			return true
		}
	}
	return false
}

// LocalPrefixes are the box's own addresses with their networks now (nil when unreadable: no
// peer but loopback passes).
func LocalPrefixes() []netip.Prefix {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	out := make([]netip.Prefix, 0, len(addrs))
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if p, err := netip.ParsePrefix(n.String()); err == nil {
				out = append(out, p)
			}
		}
	}
	return out
}

// addrOf is a connection's remote address.
func addrOf(c net.Conn) netip.Addr {
	if t, ok := c.RemoteAddr().(*net.TCPAddr); ok {
		return t.AddrPort().Addr().Unmap()
	}
	return netip.Addr{}
}
