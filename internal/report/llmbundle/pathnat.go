//go:build !router

package llmbundle

import (
	"context"
	"fmt"
	"net/netip"
)

// Section 3 (Python's _get_path_mtu_discovery and _get_nat_and_stun_telemetry): the path MTU
// with the evidence it rests on, and a NAT verdict that says only what the data shows.

const pppoeMTU = 1492

// cgnatNet is RFC 6598's shared address space.
func cgnatNet() netip.Prefix { return netip.MustParsePrefix("100.64.0.0/10") }

const notFresh = "not run (passive bundle; ask for a fresh one)"

// pmtuNote is the path MTU's explanation; the advice depends on who clamps the TCP MSS.
func pmtuNote(r PMTUResult, boxMode string) string {
	switch {
	case r.Evidence == PMTUNoAnswer:
		return "`" + probeTarget + "` did not answer pings at all, so the path MTU is unknown."
	case r.PMTU == 0:
		return "Neither 1500 nor 1492 bytes passed with DF set, and no router said why; path MTU unknown."
	case r.PMTU >= 1500:
		return "1500-byte packets with DF set pass along the route."
	}
	advice := "The box is behind another router, which is the one that has to clamp the TCP MSS; NMB cannot see " +
		"whether it does. Only if large transfers or some sites stall is that worth checking."
	if boxMode == "mode_a" {
		advice = "This box is the router: its firewall clamps the TCP MSS to the path MTU, so TCP is not affected."
	}
	ppp := ""
	if r.PMTU == pppoeMTU {
		ppp = " (consistent with PPPoE: 1500 - 8)"
	}
	return fmt.Sprintf("Path MTU is %d bytes%s. %s", r.PMTU, ppp, advice)
}

func private4(a netip.Addr) bool { return a.IsValid() && a.Is4() && a.IsPrivate() }

// natVerdict is the NAT topology in words, and whether double NAT is possible (Python's rules:
// a private hop 2 can be a second router or the ISP's point-to-point peer; a traceroute cannot
// tell them apart).
func natVerdict(hop2, gw, mapped, egress netip.Addr) (verdict string, cgnat, doubleNAT bool) {
	switch {
	case hop2.IsValid() && hop2.Is4() && cgnatNet().Contains(hop2):
		return "Hop 2 (`" + hop2.String() + "`) is in 100.64.0.0/10, consistent with carrier-grade NAT (CGNAT); " +
			"inbound port forwarding from the internet would then not reach this line.", true, false
	case private4(hop2) && private4(gw):
		return "Possibly double NAT: hop 2 (`" + hop2.String() + "`) has a private address. It is either a second router in " +
			"front of the gateway (`" + gw.String() + "`) or the ISP's point-to-point / PPP peer; a traceroute cannot " +
			"tell them apart. The gateway's own status page shows its WAN address.", false, true
	case mapped.IsValid() && egress.IsValid() && mapped != egress:
		return "Multi-WAN or symmetric carrier NAT: STUN mapped IP (`" + mapped.String() + "`) differs from the speed test's " +
			"egress IP (`" + egress.String() + "`).", false, false
	case mapped.IsValid():
		return "STUN mapped IP (`" + mapped.String() + "`) matches the public egress IP or none was recorded; no sign of a second NAT.", false, false
	}
	return "Not enough data for a NAT verdict (no STUN answer).", false, false
}

// hop2Of is the second hop's address: the fresh MTR's, else the latest traceroute's.
func hop2Of(in *input) netip.Addr {
	if len(in.act.mtr.Hops) >= 2 {
		return in.act.mtr.Hops[1].Addr
	}
	return netip.Addr{}
}

func writePathNAT(_ context.Context, in *input) ([]string, error) {
	iface := measuringIface(in)
	mtu := "N/A"
	if validIface(iface) {
		mtu = orNA(sysValue(in.d.Files, iface, "mtu"))
	}
	out := []string{"- **Configured Interface MTU**: " + code(mtu+" bytes")}
	if !in.fresh {
		return append(out, "- **Path MTU, NAT, STUN**: "+notFresh), nil
	}
	out = append(out, pmtuLines(in)...)
	return append(out, natLines(in)...), nil
}

func pmtuLines(in *input) []string {
	if in.act.pmtuErr != nil {
		return []string{"- **Discovered Path MTU (PMTU)**: " + notAvailable + reasonOf(in.act.pmtuErr)}
	}
	r := in.act.pmtu
	pm, ppp := "unknown", "no sign of it"
	if r.PMTU > 0 {
		pm = fmt.Sprintf("%d bytes", r.PMTU)
	}
	if r.PMTU == pppoeMTU {
		ppp = "consistent with PPPoE (1492 bytes)"
	}
	return []string{"- **Discovered Path MTU (PMTU)**: " + code(pm) + " (evidence: " + code(r.Evidence) + ")",
		"- **PPPoE on the path**: " + ppp,
		"- **PMTU Diagnostic Analysis**: " + pmtuNote(r, in.hist.ActiveMode)}
}

func natLines(in *input) []string {
	egress := egressIP(in.hist)
	mapped := in.act.stun.Mapped.Addr()
	verdict, cg, dbl := natVerdict(hop2Of(in), gatewayOf(in), mapped, egress)
	stun := notAvailable + "no answer"
	if in.act.stunErr != nil {
		stun = notAvailable + reasonOf(in.act.stunErr)
	} else if in.act.stun.Mapped.IsValid() {
		stun = "Mapped " + code(in.act.stun.Mapped.String()) + " via " + code(in.act.stun.Server)
	}
	double := map[bool]string{true: "possible (cannot be told from a traceroute)", false: "no sign of it"}[dbl]
	cgnat := map[bool]string{true: "consistent with CGNAT (hop 2 in 100.64.0.0/10)", false: "no sign of it"}[cg]
	return []string{"- **NAT Topology Verdict**: " + verdict,
		"- **NAT Mapping**: " + code(orDefault(in.act.stun.Mapping, "unknown")) +
			" (same public port towards two STUN servers means endpoint-independent; a different port means symmetric NAT).",
		"- **UDP STUN Probe**: " + stun,
		"- **Carrier-Grade NAT (CGNAT RFC 6598)**: " + code(cgnat) + " | **Double NAT**: " + code(double)}
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// egressIP is the newest ok speed test's public IPv4 address; invalid when none.
func egressIP(h History) netip.Addr {
	for i := len(h.Speeds) - 1; i >= 0; i-- {
		r := h.Speeds[i]
		if r.Status != "ok" || r.ClientIP == nil {
			continue
		}
		if a, err := netip.ParseAddr(*r.ClientIP); err == nil {
			return a
		}
	}
	return netip.Addr{}
}
