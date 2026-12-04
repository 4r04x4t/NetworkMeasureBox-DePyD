//go:build !router

package fulld

import (
	"net"
	"net/netip"
	"slices"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/config/value"
	"nmb/internal/netdsvc"
)

// Public results (package SMALLGAPS d; Python's [web] public_results): while the owner switches
// web.public_results on, a client of the box's own LAN may open /results and its files without
// a session. The server asks two things of every such request: the switch (publicResults) and
// the peer (lanPeer). A peer is a LAN client only when all of these hold:
//   - the connection arrived on a trusted interface (the server's network check, before this);
//   - that interface is not a VPN or tunnel (WireGuard, Tailscale, tun/tap, PPP: never a VPN
//     client, and PPP is the WAN of a router);
//   - the peer is RFC 1918, ULA or link-local (never loopback: nmb-proxy and SSH forwards arrive
//     there; never 100.64.0.0/10 or a public address);
//   - the peer is inside a prefix the interface itself holds (on the link, not routed in).

// publicKey is the switch's key. It is an access key (spec/config/keys.json): the web page never
// nor nmbd --config-set (which writes the page's file) ever writes it, so the owner switches it in
// root's nmb.conf ([web] public_results = true), and only root's file is read, per request.
const (
	publicKey     = "public_results"
	publicFullKey = webSection + "." + publicKey
	webSection    = "web"
)

// tunnelPrefixes are interface names that are never a LAN.
func tunnelPrefixes() []string { return []string{"wg", "tailscale", "tun", "tap", "ppp", "zt"} }

// publicResults is the switch now: true only for a valid true word (the key's own type check).
func (p Places) publicResults(keys *schema.Table) func() bool {
	k, known := keys.Lookup(publicFullKey)
	return func() bool {
		r := value.Check(k, collectorStore{p}.rootSection(webSection)[publicKey])
		return known && r.OK && r.Text == "true"
	}
}

// linkPrefixes are the prefixes an interface holds.
type linkPrefixes func(name string) []netip.Prefix

// kernelPrefixes reads them from the kernel.
func kernelPrefixes(name string) []netip.Prefix {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return nil
	}
	as, err := ifc.Addrs()
	if err != nil {
		return nil
	}
	var out []netip.Prefix
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// lanPeer is server.Config.PublicPeer.
func lanPeer(iface func(netip.AddrPort) (string, bool), prefixes linkPrefixes) func(netip.Addr, netip.AddrPort) bool {
	return func(peer netip.Addr, local netip.AddrPort) bool {
		a := peer.Unmap().WithZone("")
		if !a.IsValid() || a.IsLoopback() || !(a.IsPrivate() || a.IsLinkLocalUnicast()) {
			return false
		}
		name, _ := iface(local)
		if name == "" || tunnel(name) {
			return false
		}
		return slices.ContainsFunc(prefixes(name), func(p netip.Prefix) bool { return p.Masked().Contains(a) })
	}
}

// tunnel: a VPN, tunnel or PPP link, by name or by NMB's own VPN list.
func tunnel(name string) bool {
	for _, v := range netdsvc.VPNLinks {
		if name == v.Name {
			return true
		}
	}
	return slices.ContainsFunc(tunnelPrefixes(), func(p string) bool { return strings.HasPrefix(name, p) })
}
