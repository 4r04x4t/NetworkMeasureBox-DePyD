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

// forwarding writes ip_forward after every step when NMB's wish changed.
func (c *Controller) forwarding() {
	want := len(c.fwdOwners) > 0 && c.router != nil && c.st.State == StateVerified
	c.st.FwdOwners = []string{}
	for o := range c.fwdOwners {
		c.st.FwdOwners = append(c.st.FwdOwners, o)
	}
	sort.Strings(c.st.FwdOwners)
	if c.Forward == nil {
		c.st.Forwarding = false
		return
	}
	if want != c.fwdOn { // only NMB's own change is written: forwarding another owner set is left alone
		if err := c.Forward.Set(nft.FwdIPv4, want); err != nil {
			c.st.Forwarding = c.fwdOn
			return
		}
	}
	c.fwdOn, c.st.Forwarding = want, want
}
