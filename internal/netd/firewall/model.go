package firewall

import (
	"slices"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nft"
)

// Ports of NMB's own services (5.2.2 rule 13 until the listener registry exists, B-5) and the
// owner's access ports.
const (
	PortSSH    = 22
	PortWeb    = 8080 // fulld.WebPort (a test keeps them equal)
	PortIperf3 = 5201
)

// Table names and comment (5.2).
const (
	TableGuard = "nmb_guard"
	TableHost  = "nmb_host"
	comment    = "nmb:n-02"
)

func m(k nft.Kind) nft.Match                  { return nft.Match{Kind: k} }
func iif(name string) nft.Match               { return nft.Match{Kind: nft.Iif, Name: name} }
func rule(s string, ms ...nft.Match) nft.Rule { return nft.Rule{Match: ms, Stmt: s} }
func tcp(port uint16) []nft.Match {
	return []nft.Match{{Kind: nft.L4Proto, U8: unix.IPPROTO_TCP}, {Kind: nft.DPort, U16: port}}
}

// strongHost is "fib daddr . iif type != { local, broadcast, multicast }" for link name.
func strongHost(name string, neg bool) nft.Rule {
	return rule(nft.Drop, nft.Match{Kind: nft.Iif, Neg: neg, Name: name},
		nft.Match{Kind: nft.FibDaddr, Neg: true, U32: nft.RTNLocal},
		nft.Match{Kind: nft.FibDaddr, Neg: true, U32: nft.RTNBroadcast},
		nft.Match{Kind: nft.FibDaddr, Neg: true, U32: nft.RTNMulticast})
}

// common are the rules both input chains share after the uplink checks: loopback, answers,
// ICMP (5.2.1 rules 4-6) and the DHCP replies (rules 7-8).
func common() []nft.Rule {
	return []nft.Rule{
		rule(nft.Accept, iif("lo")),
		rule(nft.Accept, nft.Match{Kind: nft.CtState, U32: nft.StateEstablished | nft.StateRelated}),
		rule(nft.Drop, nft.Match{Kind: nft.CtState, U32: nft.StateInvalid}),
		rule(nft.Accept, nft.Match{Kind: nft.ICMPType, U8: 8}, nft.Match{Kind: nft.Limit, U32: 10}),
		rule(nft.Accept, nft.Match{Kind: nft.ICMPType, U8: 3}),
		rule(nft.Accept, nft.Match{Kind: nft.ICMPType, U8: 11}),
		rule(nft.Accept, nft.Match{Kind: nft.ICMPType, U8: 12}),
		rule(nft.Accept, nft.Match{Kind: nft.L4Proto, U8: unix.IPPROTO_ICMPV6}),
		rule(nft.Accept, nft.Match{Kind: nft.L4Proto, U8: unix.IPPROTO_UDP}, nft.Match{Kind: nft.SPort, U16: 67}, nft.Match{Kind: nft.DPort, U16: 68}),
		rule(nft.Accept, nft.Match{Kind: nft.L4Proto, U8: unix.IPPROTO_UDP}, nft.Match{Kind: nft.SPort, U16: 547}, nft.Match{Kind: nft.DPort, U16: 546}),
	}
}

// uplinkChecks are 5.2.2 rules 2-3 (and 5.2.3 rules 1-3) for one untrusted link: router
// adverts and neighbour solicitations before the reverse-path check (N-k), then the check.
func uplinkChecks(name string) []nft.Rule {
	return []nft.Rule{
		rule(nft.Accept, iif(name), nft.Match{Kind: nft.ICMPv6Type, U8: 134}),
		rule(nft.Accept, iif(name), nft.Match{Kind: nft.ICMPv6Type, U8: 135}),
		rule(nft.Drop, iif(name), m(nft.FibSaddr)),
	}
}

// ownerRules keep SSH and the web port open on the owner's links.
func ownerRules(owner []string) []nft.Rule {
	var out []nft.Rule
	for _, o := range owner {
		out = append(out, rule(nft.Accept, append([]nft.Match{iif(o)}, tcp(PortSSH)...)...),
			rule(nft.Accept, append([]nft.Match{iif(o)}, tcp(PortWeb)...)...))
	}
	return out
}

// Model is the standalone (and bridge) model: nmb_guard full (5.2.3) and nmb_host (5.2.2).
func Model(links []Link, owner []string) []nft.Table {
	links = slices.DeleteFunc(slices.Clone(links), func(l Link) bool { return !nft.ValidName(l.Name) }) // final drop covers them
	return []nft.Table{guard(links, owner), hostTable(links, owner)}
}

func hostTable(links []Link, owner []string) nft.Table {
	in := []nft.Rule{strongHost("lo", true)}
	for _, l := range links {
		if untrusted(l.Role) {
			in = append(in, uplinkChecks(l.Name)...)
		}
	}
	in = append(in, common()...)
	in = append(in, ownerRules(owner)...)
	for _, l := range links {
		if l.Role == RoleForeign { // N-n: NMB's own ports closed, the rest left to the system
			for _, p := range []uint16{PortSSH, PortWeb, PortIperf3} {
				in = append(in, rule(nft.Drop, append([]nft.Match{iif(l.Name)}, tcp(p)...)...))
			}
			in = append(in, rule(nft.Accept, iif(l.Name)))
		}
	}
	in = append(in, rule(nft.Drop))
	fwd := []nft.Rule{rule(nft.Accept, nft.Match{Kind: nft.CtState, U32: nft.StateEstablished | nft.StateRelated})}
	for _, l := range links {
		if untrusted(l.Role) { // the forwarding guard (N02-R07), per link (5.2.2 forward rule 3)
			fwd = append(fwd, rule(nft.Accept, iif(l.Name), nft.Match{Kind: nft.CtStatus, U32: nft.StatusDNAT}),
				rule(nft.Drop, iif(l.Name), nft.Match{Kind: nft.Oif, Neg: true, Name: l.Name}))
		}
	}
	return nft.Table{Name: TableHost, Comment: comment, Chains: []nft.Chain{
		{Name: "input", Type: nft.TypeFilter, Hook: nft.HookInput, Priority: nft.PrioFilter - 5, Rules: in},
		{Name: "forward", Type: nft.TypeFilter, Hook: nft.HookForward, Priority: nft.PrioFilter, Rules: fwd}}}
}

func guard(links []Link, owner []string) nft.Table {
	var in []nft.Rule
	for _, l := range links {
		if untrusted(l.Role) {
			in = append(in, strongHost(l.Name, false))
			in = append(in, uplinkChecks(l.Name)...)
		}
	}
	in = append(in, common()...)
	for _, l := range links {
		if !untrusted(l.Role) && l.Role != RoleLoopback { // rule 7: the rest is nmb_host's
			in = append(in, rule(nft.Accept, iif(l.Name)))
		}
	}
	in = append(in, ownerRules(owner)...)
	in = append(in, rule(nft.Drop))
	return nft.Table{Name: TableGuard, Comment: comment, Chains: []nft.Chain{
		{Name: "input", Type: nft.TypeFilter, Hook: nft.HookInput, Priority: nft.PrioFilter, Rules: in}}}
}
