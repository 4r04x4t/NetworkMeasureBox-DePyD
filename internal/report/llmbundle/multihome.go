//go:build !router

package llmbundle

import (
	"context"
	"net/netip"
	"strings"
)

// Section 2.3 (Python's _check_multihoming_arp_flux): whether the measuring link shares an IPv4
// subnet with another link of the box (ARP flux, asymmetric return path). Python compared eth0
// with wlan0; here the measuring link is compared with every other link that has an address.

const (
	pathARPIgnore   = "/proc/sys/net/ipv4/conf/all/arp_ignore"
	pathARPAnnounce = "/proc/sys/net/ipv4/conf/all/arp_announce"
)

// overlap is the first pair of IPv4 prefixes of two links that overlap.
type overlap struct {
	other      string
	mine, them netip.Prefix
}

// v4Of are a link's IPv4 prefixes, loopback left out.
func v4Of(l Link) []netip.Prefix {
	var out []netip.Prefix
	for _, p := range l.Addrs {
		if p.Addr().Is4() && !p.Addr().IsLoopback() {
			out = append(out, p)
		}
	}
	return out
}

// sharedSubnet finds another link on a subnet of the measuring link.
func sharedSubnet(links []Link, iface string) (overlap, bool) {
	var mine []netip.Prefix
	for _, l := range links {
		if l.Name == iface {
			mine = v4Of(l)
		}
	}
	for _, l := range links {
		if l.Name == iface {
			continue
		}
		for _, t := range v4Of(l) {
			if o, ok := firstOverlap(mine, t); ok {
				return overlap{l.Name, o, t}, true
			}
		}
	}
	return overlap{}, false
}

func firstOverlap(mine []netip.Prefix, t netip.Prefix) (netip.Prefix, bool) {
	for _, m := range mine {
		if m.Masked().Overlaps(t.Masked()) {
			return m, true
		}
	}
	return netip.Prefix{}, false
}

func addrList(ps []netip.Prefix) string {
	var s []string
	for _, p := range ps {
		s = append(s, p.Addr().String())
	}
	if len(s) == 0 {
		return "No IPv4"
	}
	return strings.Join(s, ", ")
}

func writeMultihome(_ context.Context, in *input) ([]string, error) {
	if in.linkErr != nil {
		return nil, in.linkErr
	}
	iface := measuringIface(in)
	var mine []netip.Prefix
	for _, l := range in.links {
		if l.Name == iface {
			mine = v4Of(l)
		}
	}
	f := in.d.Files
	out := []string{"- **Measuring Interface (" + code(iface) + ")**: " + code(addrList(mine)),
		"- **Kernel ARP Policy**: `net.ipv4.conf.all.arp_ignore = " + orNA(readText(f, pathARPIgnore)) +
			"` (Interface-bound) | `arp_announce = " + orNA(readText(f, pathARPAnnounce)) + "` (Source-bound)"}
	o, ok := sharedSubnet(in.links, iface)
	if !ok {
		return append(out, "- **Multi-homing Status**: 🟢 Clean (no other link of the box is on the measuring link's subnet)."), nil
	}
	return append(out,
		"> ⚠️ **Multi-homing Warning**: "+code(iface)+" ("+o.mine.Addr().String()+") and "+code(o.other)+" ("+
			o.them.Addr().String()+") are on the same subnet ("+code(o.mine.Masked().String())+") (risk of asymmetric routing / ARP flux).",
		"> **Diagnostic Impact**: the router can send the answers to the other link's MAC address, so Wi-Fi delay and "+
			"jitter can show up in wired tests. Recommended: switch the other link off during wired tests or move it to its own subnet."), nil
}
