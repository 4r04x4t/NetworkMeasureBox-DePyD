//go:build !router

package server

import (
	"net/netip"
	"slices"
	"strings"
)

// Who may use the factory login admin/admin (package S-01h, brief D5(a); owner decisions
// 2026-12-03). It is an extra restriction on top of the network's trust, never a grant: F-04e's
// rule "address classes are never used for trust" still holds, because a request from an
// untrusted network is refused before this is asked.
//
// The default is taken only when the request arrived on a trusted network and the peer, after
// Unmap, is loopback, RFC 1918, IPv6 ULA fc00::/7 or link-local fe80::/10; or it is in RFC 6598's
// 100.64.0.0/10 (Tailscale) and the connection's local interface is tailscale* or listed in
// [web] trusted_interfaces. 100.64.0.0/10 is also carrier-grade NAT, so the address alone never
// counts.

var (
	cgnat = netip.MustParsePrefix("100.64.0.0/10")
	ula   = netip.MustParsePrefix("fc00::/7")
)

// tailscalePrefix is the name Tailscale gives its interfaces (tailscale0, ...).
const tailscalePrefix = "tailscale"

// defaultAllowed is D5(a) for a request; trusted is the network's verdict.
func (s *Server) defaultAllowed(x *exchange) bool {
	if !x.trusted {
		return false
	}
	var name string
	var listed bool
	if s.cfg.Interface != nil {
		name, listed = s.cfg.Interface(x.local)
	}
	return DefaultPeer(x.peer, name, listed)
}

// DefaultPeer is D5(a)'s address rule: peer is an accepted class, given the name of the local
// interface the connection arrived on and whether it is listed in trusted_interfaces.
func DefaultPeer(peer netip.Addr, iface string, listed bool) bool {
	a := peer.Unmap().WithZone("")
	switch {
	case !a.IsValid():
		return false
	case a.IsLoopback(), a.Is4() && a.IsPrivate(), a.Is6() && ula.Contains(a), a.Is6() && a.IsLinkLocalUnicast():
		return true
	case a.Is4() && cgnat.Contains(a):
		return listed || strings.HasPrefix(iface, tailscalePrefix)
	}
	return false
}

// InterfaceTrust is the one source of Config.Trust and Config.Interface (S-01g's trust seam and
// S-01h's D5(a)): the machine's address-to-interface table and [web] trusted_interfaces. The
// wiring (P-10) builds it from the kernel's address list (netlink RTM_GETADDR, or
// net.Interfaces with each one's Addrs), refreshed when the list changes, and passes
// it.Trust and it.Interface to the server, so both answers always come from the same table.
type InterfaceTrust struct {
	// Lookup names the interface that holds a local address; false: none does.
	Lookup func(local netip.Addr) (string, bool)
	// Listed is [web] trusted_interfaces.
	Listed []string
}

// Trust is Config.Trust: loopback, or an address of a listed interface, is trusted.
func (it InterfaceTrust) Trust(local netip.AddrPort) Network {
	if local.Addr().Unmap().IsLoopback() {
		return NetTrusted
	}
	name, ok := it.name(local)
	switch {
	case !ok:
		return NetUnknown
	case slices.Contains(it.Listed, name):
		return NetTrusted
	}
	return NetUntrusted
}

// Interface is Config.Interface.
func (it InterfaceTrust) Interface(local netip.AddrPort) (string, bool) {
	name, ok := it.name(local)
	if !ok {
		return "", false
	}
	return name, slices.Contains(it.Listed, name)
}

// name is the interface of a local address: a link-local address carries its zone, which is
// the interface's name; any other is looked up.
func (it InterfaceTrust) name(local netip.AddrPort) (string, bool) {
	a := local.Addr()
	if z := a.Zone(); z != "" {
		return z, true
	}
	if it.Lookup == nil {
		return "", false
	}
	return it.Lookup(a.Unmap())
}
