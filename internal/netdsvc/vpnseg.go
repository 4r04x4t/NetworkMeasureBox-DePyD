//go:build !router

package netdsvc

import (
	"slices"

	"nmb/internal/netd/firewall"
	"nmb/platform/linux/rtnl"
)

// The VPN segments for the DNS forwarder (packages SEC-FLOOD2, N-14): in router mode every VPN
// link the owner runs that NMB made (its name, kind and NMB alias, as the firewall trusts it)
// and its IPv4 address are published in the LAN file's segments, so nmb-adblock binds that
// address on that link and answers the VPN's clients too. A foreign link of such a name is
// never published. A new VPN adds one entry to VPNLinks.

// VPNLinkSpec names one VPN link the forwarder may serve.
type VPNLinkSpec struct {
	Name  string
	Kinds []string // the kinds NMB makes it as
	Alias string
}

// VPNLinks are the VPN links published, in this order (WireGuard first).
var VPNLinks = []VPNLinkSpec{{Name: firewall.VPNLink, Kinds: []string{"wireguard"}, Alias: firewall.VPNAlias},
	{Name: firewall.OVPNLink, Kinds: firewall.OVPNKinds, Alias: firewall.OVPNAlias}}

// vpnSegments are the VPN links' segments in s, in VPNLinks' order.
func vpnSegments(s *rtnl.Snapshot) []segment {
	if s == nil {
		return nil
	}
	var out []segment
	for _, spec := range VPNLinks {
		for idx, l := range s.Links {
			if l.Name != spec.Name || !slices.Contains(spec.Kinds, l.Kind) || l.Alias != spec.Alias {
				continue
			}
			if p, ok := linkV4(s, idx); ok {
				out = append(out, segment{Link: l.Name, Addr: p})
			}
		}
	}
	return out
}

// refreshVPN publishes the LAN file again when a VPN segment came, went or changed.
func (a *applier) refreshVPN(s *rtnl.Snapshot) {
	segs := vpnSegments(s)
	if slices.Equal(segs, a.vpnSegs) {
		return
	}
	a.vpnSegs = segs
	a.publish()
}

// linkV4 is the first non-loopback IPv4 prefix of link idx.
func linkV4(s *rtnl.Snapshot, idx int32) (string, bool) {
	for _, a := range s.Addrs {
		if a.Link == idx && a.Prefix.Addr().Is4() && !a.Prefix.Addr().IsLoopback() {
			return a.Prefix.String(), true
		}
	}
	return "", false
}
