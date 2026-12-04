package firewall

import (
	"slices"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nft"
)

// Router roles (brief N-02 5.1, N-03 3.6).
const (
	RoleLAN = "lan"
	RoleDMZ = "dmz"
)

// TableNAT is the router's table (brief N-02 5.2.4).
const TableNAT = "nmb_nat"

// RouterLinks names the router's links; DMZ is optional. The WAN is policed as an uplink.
type RouterLinks struct {
	LAN string `json:"lan"`
	WAN string `json:"wan"`
	DMZ string `json:"dmz,omitempty"`
	// PPP is the PPPoE session's link over the WAN (wan_proto pppoe): it is the uplink the
	// LAN's traffic leaves by, masqueraded and clamped as the WAN is.
	PPP string `json:"ppp,omitempty"`
}

// uplinks are the links the LAN's traffic leaves by: the WAN and, with PPPoE, its session.
func (r RouterLinks) uplinks() []string {
	if r.PPP == "" {
		return []string{r.WAN}
	}
	return []string{r.WAN, r.PPP}
}

// Valid reports names of the grammar, a LAN and a WAN, and no link in two roles.
func (r RouterLinks) Valid() bool {
	if !nft.ValidName(r.LAN) || !nft.ValidName(r.WAN) || r.LAN == r.WAN {
		return false
	}
	if r.PPP != "" && (!nft.ValidName(r.PPP) || r.PPP == r.LAN || r.PPP == r.WAN || r.PPP == r.DMZ) {
		return false
	}
	return r.DMZ == "" || (nft.ValidName(r.DMZ) && r.DMZ != r.LAN && r.DMZ != r.WAN)
}

// WithRouter gives the router's links their roles on top of the kernel roles.
func WithRouter(links []Link, r RouterLinks) []Link {
	out := slices.Clone(links)
	for i := range out {
		switch out[i].Name {
		case r.LAN:
			out[i].Role = RoleLAN
		case r.WAN, r.PPP:
			out[i].Role = RoleUplink
		case r.DMZ:
			out[i].Role = RoleDMZ
		}
	}
	return out
}

// RouterModel is the standalone model with the LAN and DMZ input rules, plus nmb_nat:
// masquerade on the WAN for IPv4 only, and a forward chain that passes LAN→WAN, LAN→DMZ and
// DMZ→WAN, answers and forwarded ports, with the MSS clamp; everything else is dropped.
func RouterModel(links []Link, owner []string, r RouterLinks, fwds ...PortForward) []nft.Table {
	links = WithRouter(links, r)
	tables := Model(links, owner)
	host := &tables[1]
	in := host.Chains[0].Rules
	last := in[len(in)-1] // the final drop
	in = append(in[:len(in)-1], routerInput(r)...)
	host.Chains[0].Rules = append(in, last)
	return append(tables, natTable(r, fwds))
}

func udp(port uint16) []nft.Match {
	return []nft.Match{{Kind: nft.L4Proto, U8: unix.IPPROTO_UDP}, {Kind: nft.DPort, U16: port}}
}

// routerInput: the LAN reaches the box; the DMZ only its DHCP and DNS (REQ-CL-0094).
func routerInput(r RouterLinks) []nft.Rule {
	out := []nft.Rule{rule(nft.Accept, iif(r.LAN))}
	if r.DMZ == "" {
		return out
	}
	for _, ms := range [][]nft.Match{udp(67), udp(53), tcp(53)} {
		out = append(out, rule(nft.Accept, append([]nft.Match{iif(r.DMZ)}, ms...)...))
	}
	return append(out, rule(nft.Drop, iif(r.DMZ)))
}

func oif(name string) nft.Match { return nft.Match{Kind: nft.Oif, Name: name} }

func natTable(r RouterLinks, fwds []PortForward) nft.Table {
	var fwd, post []nft.Rule
	for _, up := range r.uplinks() {
		fwd = append(fwd, rule(nft.ClampMSS, oif(up), m(nft.TCPSyn)), rule(nft.ClampMSS, iif(up), m(nft.TCPSyn)))
	}
	fwd = append(fwd, rule(nft.Accept, nft.Match{Kind: nft.CtState, U32: nft.StateEstablished | nft.StateRelated}),
		rule(nft.Drop, nft.Match{Kind: nft.CtState, U32: nft.StateInvalid}))
	for _, up := range r.uplinks() {
		fwd = append(fwd, rule(nft.Accept, iif(up), oif(r.LAN), nft.Match{Kind: nft.CtStatus, U32: nft.StatusDNAT}), rule(nft.Accept, iif(r.LAN), oif(up)))
		if r.DMZ != "" {
			fwd = append(fwd, rule(nft.Accept, iif(r.DMZ), oif(up)))
		}
	}
	if r.DMZ != "" {
		fwd = append(fwd, rule(nft.Accept, iif(r.LAN), oif(r.DMZ)))
	}
	fwd = append(fwd, rule(nft.Drop))
	// The box's own DHCP client on the WAN sends from 0.0.0.0 before it has an address:
	// masquerading would drop it (no address to take), so it leaves untranslated.
	post = append(post, rule(nft.Accept, oif(r.WAN), nft.Match{Kind: nft.L4Proto, U8: unix.IPPROTO_UDP}, nft.Match{Kind: nft.SPort, U16: 68}, nft.Match{Kind: nft.DPort, U16: 67}))
	for _, up := range r.uplinks() {
		post = append(post, rule(nft.Masquerade, oif(up), nft.Match{Kind: nft.NfProto, U8: unix.NFPROTO_IPV4}))
	}
	t := nft.Table{Name: TableNAT, Comment: comment, Chains: []nft.Chain{
		{Name: "forward", Type: nft.TypeFilter, Hook: nft.HookForward, Priority: nft.PrioFilter + 5, Rules: fwd},
		{Name: "postrouting", Type: nft.TypeNAT, Hook: nft.HookPostrouting, Priority: nft.PrioSrcNAT, Rules: post}}}
	if pre := prerouting(r, fwds); pre != nil {
		t.Chains = append(t.Chains, *pre)
	}
	return t
}
