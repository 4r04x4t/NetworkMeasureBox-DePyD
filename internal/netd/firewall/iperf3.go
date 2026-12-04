package firewall

import (
	"slices"

	"nmb/platform/linux/nft"
)

// The box's own iPerf3 server (package G3c): while nmb-iperf3 is on, TCP 5201 opens on the
// owner's links in standalone and bridge mode, before the final drop of both input chains, and
// nowhere else. Router mode's LAN already reaches the box and its uplinks stay closed, so
// router mode adds nothing. nmb-iperf3 itself takes only peers of the box's own private
// networks.

// iperfInput adds the accept of TCP 5201 on each owner link to every input chain.
func iperfInput(tables []nft.Table, owner []string) []nft.Table {
	out := slices.Clone(tables)
	for i := range out {
		t := &out[i]
		t.Chains = slices.Clone(t.Chains)
		for j := range t.Chains {
			ch := &t.Chains[j]
			if ch.Hook != nft.HookInput || len(ch.Rules) == 0 {
				continue
			}
			var add []nft.Rule
			for _, o := range owner {
				add = append(add, rule(nft.Accept, append([]nft.Match{iif(o)}, tcp(PortIperf3)...)...))
			}
			rs := slices.Clone(ch.Rules)
			last := rs[len(rs)-1] // every input chain ends with its drop
			ch.Rules = append(append(rs[:len(rs)-1], add...), last)
		}
	}
	return out
}

// iperfOn: the server is on (nil Iperf3: never).
func (c *Controller) iperfOn() bool { return c.Iperf3 != nil && c.Iperf3() }
