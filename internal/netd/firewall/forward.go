package firewall

import (
	"sort"

	"nmb/platform/linux/nft"
)

// SetRouter sets router mode's links (nil: no router). Invalid links are refused.
func (c *Controller) SetRouter(r *RouterLinks) bool {
	if r != nil && !r.Valid() {
		return false
	}
	c.router = r
	c.RequestForwarding("router", r != nil)
	return true
}

// RequestForwarding records whether owner wants IPv4 forwarding (brief N-02 5.4). Forwarding
// is on only while an owner wants it, router mode's tables are in place and verified.
func (c *Controller) RequestForwarding(owner string, on bool) {
	if c.fwdOwners == nil {
		c.fwdOwners = map[string]bool{}
	}
	if on {
		c.fwdOwners[owner] = true
	} else {
		delete(c.fwdOwners, owner)
	}
}

// forwarding writes the keys after every step when NMB's wish changed. Router mode's owner
// counts only with its tables verified, the VPN's only with nmb_vpn verified (KF-0017); IPv6
// forwarding is the VPN's alone, for its ULA range, and only when the uplinks keep their router
// adverts (KF-0158).
func (c *Controller) forwarding() {
	vpn := c.fwdOwners[OwnerVPN] && c.vpnOK
	ovpn := c.fwdOwners[OwnerOVPN] && c.ovpnOK
	want := c.fwdOwners["router"] && c.router != nil && c.st.State == StateVerified || vpn || ovpn
	want6 := c.raOK && (vpn && c.vpn != nil && c.vpn.Subnet6.IsValid() || ovpn && c.ovpn != nil && c.ovpn.Subnet6.IsValid())
	c.noteOwners(vpn, ovpn)
	if c.Forward == nil {
		c.st.Forwarding = false
		return
	}
	c.fwdOn = c.set(nft.FwdIPv4, want, c.fwdOn)
	c.fwd6On = c.set(nft.FwdIPv6, want6, c.fwd6On)
	c.noteForwarding()
}

// noteForwarding records the keys as written in the status.
func (c *Controller) noteForwarding() {
	c.st.Forwarding = c.fwdOn
	if c.st.VPN != nil {
		c.st.VPN.Forwarding6 = c.fwd6On
	}
	if c.st.OVPN != nil {
		c.st.OVPN.Forwarding6 = c.fwd6On
	}
}

// noteOwners records the owners of the wish in the status, and why a VPN's IPv6 stays off
// when the uplinks take router adverts.
func (c *Controller) noteOwners(vpn, ovpn bool) {
	c.st.FwdOwners = []string{}
	for o := range c.fwdOwners {
		c.st.FwdOwners = append(c.st.FwdOwners, o)
	}
	sort.Strings(c.st.FwdOwners)
	if c.raOK {
		return
	}
	if c.st.VPN != nil && vpn && c.vpn.Subnet6.IsValid() {
		c.st.VPN.Reason6 = VPNRAUnsafe
	}
	if c.st.OVPN != nil && ovpn && c.ovpn.Subnet6.IsValid() {
		c.st.OVPN.Reason6 = VPNRAUnsafe
	}
}

// set writes key only when NMB's own wish changed: forwarding another owner set is left alone.
func (c *Controller) set(key string, want, cur bool) bool {
	if want == cur {
		return cur
	}
	if err := c.Forward.Set(key, want); err != nil {
		return cur
	}
	return want
}
