package firewall

import (
	"context"
	"net/netip"
	"slices"

	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
)

// The WireGuard server's inputs (brief N-13 4.9, N-02 5.4): nmb-wg tells netd its link, port
// and ranges; netd alone writes the rules and the forwarding keys (KF-0017).
const (
	RoleVPN  = "vpn"
	TableVPN = "nmb_vpn"
	VPNLink  = "nmbwg0"        // the only link accepted as the VPN (nmb-wg's link name)
	VPNAlias = "nmb:wireguard" // and its alias: a foreign link of that name is never trusted
	OwnerVPN = "vpn"
)

// VPN reasons of the status.
const (
	VPNActive      = "active"
	VPNNoLink      = "no_link"
	VPNApplyFailed = "apply_failed"
	VPNVerifyFail  = "verify_failed"
	VPNRAUnsafe    = "accept_ra" // IPv6 forwarding left off: an uplink takes router adverts in the kernel
)

// VPN is what nmb-wg reports while its link exists.
type VPN struct {
	Port    uint16       `json:"port"`
	Subnet4 netip.Prefix `json:"subnet4"`
	Subnet6 netip.Prefix `json:"subnet6"`
}

// VPNStatus is the VPN part of the firewall's status.
type VPNStatus struct {
	State       string `json:"state"`
	Port        uint16 `json:"port"`
	Forwarding6 bool   `json:"forwarding6"`
	Reason6     string `json:"reason6,omitempty"`
}

// reservedPorts are the ports of NMB's own servers and the owner's access (brief N-13 5).
var reservedPorts = []uint16{PortSSH, 53, 67, 68, 546, 547, PortWeb, PortIperf3}

var ula = netip.MustParsePrefix("fc00::/7")

// Valid reports a usable port and private ranges of the brief's sizes.
func (v VPN) Valid() bool {
	a4, a6 := v.Subnet4.Addr(), v.Subnet6.Addr()
	ok4 := a4.Is4() && a4.IsPrivate() && v.Subnet4.Bits() >= 16 && v.Subnet4.Bits() <= 30
	ok6 := !v.Subnet6.IsValid() || (a6.Is6() && !a6.Is4In6() && ula.Contains(a6) && v.Subnet6.Bits() >= 48 && v.Subnet6.Bits() <= 120)
	return v.Port != 0 && !slices.Contains(reservedPorts, v.Port) && ok4 && ok6
}

// SetVPN sets the WireGuard server's inputs (nil: none). Invalid inputs are refused.
func (c *Controller) SetVPN(v *VPN) bool {
	if v != nil && !v.Valid() {
		return false
	}
	c.vpn = v
	c.RequestForwarding(OwnerVPN, v != nil)
	return true
}

// vpnLink reports whether the snapshot holds NMB's own WireGuard link.
func vpnLink(s *rtnl.Snapshot) bool {
	for _, l := range s.Links {
		if l.Name == VPNLink && l.Kind == "wireguard" && l.Alias == VPNAlias {
			return true
		}
	}
	return false
}

// WithVPN gives NMB's WireGuard link the VPN role (trusted like the LAN, brief N-13 4.9).
func WithVPN(links []Link) []Link {
	out := slices.Clone(links)
	for i := range out {
		if out[i].Name == VPNLink {
			out[i].Role = RoleVPN
		}
	}
	return out
}

// vpnInput opens the box to the VPN's clients and the WireGuard port on every link; it goes
// before the final drop of each input chain, and router mode's forward chain passes the clients.
func vpnInput(tables []nft.Table, v VPN) []nft.Table {
	out := slices.Clone(tables)
	for i := range out {
		t := &out[i]
		t.Chains = slices.Clone(t.Chains)
		for j := range t.Chains {
			ch := &t.Chains[j]
			var add []nft.Rule
			switch {
			case ch.Hook == nft.HookInput:
				add = []nft.Rule{rule(nft.Accept, iif(VPNLink)), rule(nft.Accept, udp(v.Port)...)}
			case t.Name == TableNAT && ch.Hook == nft.HookForward:
				add = []nft.Rule{rule(nft.Accept, iif(VPNLink), nft.Match{Kind: nft.Oif, Neg: true, Name: VPNLink})}
			default:
				continue
			}
			rs := slices.Clone(ch.Rules)
			last := rs[len(rs)-1] // every input chain and router's forward chain end with a drop
			ch.Rules = append(append(rs[:len(rs)-1], add...), last)
		}
	}
	return out
}

// vpnTable is nmb_vpn, kept whether the firewall enforces or not: the clients reach the
// uplinks' networks and the router's LAN and DMZ, never each other; nothing new reaches them
// from outside; the uplinks keep the forwarding guard; masquerade of both families towards the
// uplinks (NAT66 for the ULA, as Python).
func vpnTable(links []Link) nft.Table {
	fwd := []nft.Rule{
		rule(nft.Accept, nft.Match{Kind: nft.CtState, U32: nft.StateEstablished | nft.StateRelated}),
		rule(nft.Drop, nft.Match{Kind: nft.CtState, U32: nft.StateInvalid}),
		rule(nft.Drop, iif(VPNLink), oif(VPNLink)),
		rule(nft.Accept, iif(VPNLink)),
		rule(nft.Drop, oif(VPNLink)),
	}
	var post []nft.Rule
	for _, l := range links {
		if untrusted(l.Role) {
			fwd = append(fwd, rule(nft.Accept, iif(l.Name), nft.Match{Kind: nft.CtStatus, U32: nft.StatusDNAT}),
				rule(nft.Drop, iif(l.Name), nft.Match{Kind: nft.Oif, Neg: true, Name: l.Name}))
			post = append(post, rule(nft.Masquerade, iif(VPNLink), oif(l.Name)))
		}
	}
	return nft.Table{Name: TableVPN, Comment: comment, Chains: []nft.Chain{
		{Name: "forward", Type: nft.TypeFilter, Hook: nft.HookForward, Priority: nft.PrioFilter + 10, Rules: fwd},
		{Name: "postrouting", Type: nft.TypeNAT, Hook: nft.HookPostrouting, Priority: nft.PrioSrcNAT + 5, Rules: post}}}
}

// vpnStep keeps nmb_vpn in step with the inputs and the link; it runs after every step.
func (c *Controller) vpnStep(ctx context.Context, s *rtnl.Snapshot, links []Link) {
	c.vpnOK = false
	if c.vpn == nil {
		c.st.VPN = nil
		c.dropVPN(ctx)
		return
	}
	c.st.VPN = &VPNStatus{State: VPNNoLink, Port: c.vpn.Port}
	if !vpnLink(s) {
		c.dropVPN(ctx)
		return
	}
	t := vpnTable(links)
	if text := nft.Text(t); text != c.vpnApplied {
		if err := c.Backend.Apply(ctx, []nft.Table{t}); err != nil {
			c.st.VPN.State = VPNApplyFailed
			return
		}
		c.vpnApplied = text
	}
	if d, err := c.Backend.Verify(ctx, t); d != "" || err != nil {
		c.st.VPN.State = VPNVerifyFail
		c.vpnApplied = "stale:" + c.vpnApplied
		return
	}
	c.st.VPN.State, c.vpnOK = VPNActive, true
}

func (c *Controller) dropVPN(ctx context.Context) {
	if c.vpnApplied == "" {
		return
	}
	if err := c.Backend.Remove(ctx, []string{TableVPN}); err == nil {
		c.vpnApplied = ""
	}
}

// raSafe: IPv6 forwarding stops kernel router adverts on a link with accept_ra 1 (KF-0158),
// so it is switched on only when no uplink has that value (0: another program reads the
// adverts; 2: the kernel keeps them). Unknown counts as unsafe.
func (c *Controller) raSafe(links []Link) bool {
	if c.AcceptRA == nil {
		return false
	}
	for _, l := range links {
		if untrusted(l.Role) {
			if v, ok := c.AcceptRA(l.Name); !ok || v == 1 {
				return false
			}
		}
	}
	return true
}
