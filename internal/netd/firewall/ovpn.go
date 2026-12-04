package firewall

import (
	"context"
	"net/netip"
	"slices"

	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
)

// The OpenVPN server's inputs (brief N-14 4.6, part N-14b): nmb-ovpn tells netd its port,
// protocol, ranges and whether its clients may reach the LAN; netd alone writes the rules and
// the forwarding keys (KF-0017). The clients get the internet (masquerade), the box's web, DNS
// and SSH, and the private networks only with lan_access on.
const (
	RoleOVPN  = "ovpn"
	TableOVPN = "nmb_ovpn"
	OVPNLink  = "nmbovpn0"    // ovpn.Link (a test keeps them equal)
	OVPNAlias = "nmb:openvpn" // ovpn.LinkAlias: a foreign link of that name is never trusted
	OwnerOVPN = "ovpn"
)

// OVPNKinds are the kinds of OpenVPN's link (ovpn.LinkKinds): "ovpn" with the kernel's data
// channel offload, "tun" without.
var OVPNKinds = []string{"ovpn", "tun"}

// OVPN is what nmb-ovpn reports while its server runs.
type OVPN struct {
	Port    uint16       `json:"port"`
	Proto   string       `json:"proto"`
	Subnet4 netip.Prefix `json:"subnet4"`
	Subnet6 netip.Prefix `json:"subnet6"`
	LAN     bool         `json:"lan"`
}

// ICMP echo request types (RFC 792, RFC 4443).
const (
	icmpEcho  = 8
	icmp6Echo = 128
)

// ovpnBoxPorts are the box's services a client reaches: SSH, the web and DNS.
var ovpnBoxPorts = []uint16{PortSSH, PortWeb, 53}

// privateNets are the destinations a client reaches only with lan_access on: the LAN and every
// other private, shared or link-local network.
var privateNets = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
}

// Valid reports a usable port and protocol and private ranges of the brief's sizes.
func (o OVPN) Valid() bool {
	return (o.Proto == ProtoUDP || o.Proto == ProtoTCP) &&
		VPN{Port: o.Port, Subnet4: o.Subnet4, Subnet6: o.Subnet6}.Valid()
}

// SetOVPN sets the OpenVPN server's inputs (nil: none). Invalid inputs, and a UDP port or a
// range WireGuard already has, are refused.
func (c *Controller) SetOVPN(o *OVPN) bool {
	if o != nil && (!o.Valid() || c.clashesWG(*o)) {
		return false
	}
	c.ovpn = o
	c.RequestForwarding(OwnerOVPN, o != nil)
	return true
}

func (c *Controller) clashesWG(o OVPN) bool {
	if c.vpn == nil {
		return false
	}
	w := c.vpn
	return (o.Proto == ProtoUDP && o.Port == w.Port) || o.Subnet4.Overlaps(w.Subnet4) ||
		(o.Subnet6.IsValid() && w.Subnet6.IsValid() && o.Subnet6.Overlaps(w.Subnet6))
}

// ovpnPort is the OpenVPN port of a protocol (0: none).
func (c *Controller) ovpnPort(proto string) uint16 {
	if c.ovpn == nil || c.ovpn.Proto != proto {
		return 0
	}
	return c.ovpn.Port
}

// ovpnLink reports whether the snapshot holds NMB's own OpenVPN link.
func ovpnLink(s *rtnl.Snapshot) bool {
	for _, l := range s.Links {
		if l.Name == OVPNLink && slices.Contains(OVPNKinds, l.Kind) && l.Alias == OVPNAlias {
			return true
		}
	}
	return false
}

// WithOVPN gives NMB's OpenVPN link its role (not policed as an uplink).
func WithOVPN(links []Link) []Link {
	out := slices.Clone(links)
	for i := range out {
		if out[i].Name == OVPNLink {
			out[i].Role = RoleOVPN
		}
	}
	return out
}

func l4(proto string, port uint16) []nft.Match {
	if proto == ProtoTCP {
		return tcp(port)
	}
	return udp(port)
}

// ovpnInput opens the OpenVPN port on every link and the box's SSH, web and DNS to the
// clients; router mode's forward chain passes the clients (nmb_ovpn decides where to).
func ovpnInput(tables []nft.Table, o OVPN) []nft.Table {
	in := []nft.Rule{rule(nft.Accept, l4(o.Proto, o.Port)...)}
	for _, p := range ovpnBoxPorts {
		in = append(in, rule(nft.Accept, append([]nft.Match{iif(OVPNLink)}, tcp(p)...)...))
	}
	in = append(in, rule(nft.Accept, append([]nft.Match{iif(OVPNLink)}, udp(53)...)...),
		rule(nft.Accept, iif(OVPNLink), nft.Match{Kind: nft.ICMPType, U8: icmpEcho}),
		rule(nft.Accept, iif(OVPNLink), nft.Match{Kind: nft.ICMPv6Type, U8: icmp6Echo}))
	return beforeDrop(tables, in, []nft.Rule{rule(nft.Accept, iif(OVPNLink), nft.Match{Kind: nft.Oif, Neg: true, Name: OVPNLink})})
}

// ovpnTable is nmb_ovpn, kept whether the firewall enforces or not: as nmb_vpn, but without
// lan_access the clients reach no private network.
func ovpnTable(links []Link, o OVPN) nft.Table {
	var limits []nft.Rule
	if !o.LAN {
		for _, p := range privateNets {
			limits = append(limits, rule(nft.Drop, iif(OVPNLink), nft.Match{Kind: nft.Daddr, Net: p}))
		}
	}
	return tunnelTable(TableOVPN, OVPNLink, 11, limits, links)
}

// ovpnStep keeps nmb_ovpn in step with the inputs and the link; it runs after every step.
func (c *Controller) ovpnStep(ctx context.Context, s *rtnl.Snapshot, links []Link) {
	c.st.OVPN, c.ovpnOK = nil, false
	if c.ovpn == nil {
		c.dropTable(ctx, TableOVPN, &c.ovpnApplied)
		return
	}
	c.st.OVPN = &VPNStatus{Port: c.ovpn.Port}
	c.st.OVPN.State = c.tunnelStep(ctx, ovpnLink(s), ovpnTable(links, *c.ovpn), &c.ovpnApplied)
	c.ovpnOK = c.st.OVPN.State == VPNActive
}

// OVPNSegment is the OpenVPN link and the box's address on it while nmb_ovpn is verified (the
// forwarder serves the clients there); ok false otherwise.
func (c *Controller) OVPNSegment(s *rtnl.Snapshot) (string, netip.Prefix, bool) {
	if !c.ovpnOK || c.ovpn == nil || s == nil {
		return "", netip.Prefix{}, false
	}
	for _, l := range s.Links {
		if l.Name != OVPNLink {
			continue
		}
		for _, a := range s.Addrs {
			if a.Link == l.Index && a.Prefix.Addr().Is4() && c.ovpn.Subnet4.Contains(a.Prefix.Addr()) {
				return OVPNLink, a.Prefix, true
			}
		}
	}
	return "", netip.Prefix{}, false
}
