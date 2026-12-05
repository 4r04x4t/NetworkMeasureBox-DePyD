//go:build !router

package llmbundle

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Section 8: each target's 24 hours from the minute rows, its loss pattern, and the LAN vs. WAN
// verdict on the residual loss (Python's verdict chain, in the same order).

const (
	chronicPct = 0.5 // residual loss from here is chronic
	silentPct  = 90.0
	publicOK   = 5.0 // public targets under this average answer, so forwarding works
)

// targetStats are one target's sums over its minutes.
type targetStats struct {
	t                  Target
	sent, lost         int64
	avgUs              *int64
	minUs, maxUs       *int64
	pattern            lossPattern
	hasPattern         bool
	sumUs, answeredMin int64
}

func (s *targetStats) add(m Minute) {
	s.sent += m.Sent
	s.lost += m.Lost
	if m.RTTAvg != nil && m.Sent > m.Lost {
		s.sumUs += *m.RTTAvg * (m.Sent - m.Lost)
		s.answeredMin += m.Sent - m.Lost
	}
	if m.RTTMin != nil && (s.minUs == nil || *m.RTTMin < *s.minUs) {
		v := *m.RTTMin
		s.minUs = &v
	}
	if m.RTTMax != nil && (s.maxUs == nil || *m.RTTMax > *s.maxUs) {
		v := *m.RTTMax
		s.maxUs = &v
	}
}

// roleOrder puts the gateway first, the ISP's first hop second, then the rest by id.
func roleOrder(r string) int {
	switch r {
	case roleGateway:
		return 1
	case roleISPHop:
		return 2
	}
	return 3
}

// statsOf sums the minutes per target and adds each loss pattern.
func statsOf(in *input) []*targetStats {
	by := map[int64]*targetStats{}
	var out []*targetStats
	for _, t := range in.hist.Targets {
		s := &targetStats{t: t}
		by[t.ID] = s
		out = append(out, s)
	}
	for _, m := range in.hist.Minutes {
		if s := by[m.Target]; s != nil {
			s.add(m)
		}
	}
	from, to := in.now.Add(-Window).UnixMilli(), in.now.UnixMilli()
	win := explainedWindows(in.hist, from, to)
	for _, s := range out {
		if s.answeredMin > 0 {
			v := s.sumUs / s.answeredMin
			s.avgUs = &v
		}
		if s.sent > 0 && s.lost > 0 {
			s.pattern, s.hasPattern = patternOf(s.sent, s.lost, in.hist.Lost[s.t.ID], win, from, to, interval(in)), true
		}
	}
	slices.SortStableFunc(out, func(a, b *targetStats) int { return roleOrder(a.t.Role) - roleOrder(b.t.Role) })
	return out
}

// hopRole: a private address cannot be the ISP's public edge; it is an ONT or upstream router.
func hopRole(s *targetStats) string {
	role := orDefault(s.t.Role, "Public DNS")
	if a, err := netip.ParseAddr(s.t.Addr); err == nil && role == roleISPHop && a.IsPrivate() {
		return "Upstream Router/ONT (private address)"
	}
	return role
}

func pingRow(s *targetStats) string {
	loss, sent, pat := dash, "(Awaiting samples)", "Continuous pristine delivery"
	if s.sent > 0 {
		loss, sent = fmt.Sprintf("%.2f%%", float64(s.lost)/float64(s.sent)*100), fmt.Sprint(s.sent)
	}
	if s.hasPattern {
		pat = s.pattern.pattern
		if s.pattern.maxStreak > 0 {
			pat = fmt.Sprintf("Max streak: %d (%s)", s.pattern.maxStreak, pat)
		}
	}
	mm := dash
	if s.minUs != nil && s.maxUs != nil {
		mm = fmt.Sprintf("%.1f / %.1f ms", float64(*s.minUs)/1000, float64(*s.maxUs)/1000)
	}
	return row(code(s.t.Addr), "**"+hopRole(s)+"**", cell(s.t.Label), sent, fmt.Sprint(s.lost), "**"+loss+"**",
		ms(s.avgUs, 2), mm, pat)
}

// residual is a target's loss for the verdict: the pattern's residual, or the raw loss.
func (s *targetStats) residual() float64 {
	if s.hasPattern {
		return s.pattern.residualPct
	}
	return 0
}

func writePings(_ context.Context, in *input) ([]string, error) {
	if in.histErr != nil {
		return nil, in.histErr
	}
	stats := statsOf(in)
	out := header("Target IP", "Role / Purpose", "Label", "Sent", "Lost", "Loss %", "Avg RTT", "Min / Max RTT", "Loss Pattern (Distribution)")
	explained := 0
	for _, s := range stats {
		out = append(out, pingRow(s))
		explained += s.pattern.explain
	}
	out = append(out, "")
	if len(explainedWindows(in.hist, in.now.Add(-Window).UnixMilli(), in.now.UnixMilli())) > 0 {
		out = append(out, fmt.Sprintf("> Loss during the box's own actions (mode change, update, restart) and during recorded "+
			"outages is left out of the verdict below (%d loss burst(s) fell into those times); the table above shows all of it.", explained))
	}
	return append(out, lossVerdict(stats)), nil
}

// verdictIn are the residual losses the verdict compares.
type verdictIn struct {
	gw, hop     *float64
	gwIP, hopIP string
	public      []float64
}

func verdictInputs(stats []*targetStats) verdictIn {
	var v verdictIn
	for _, s := range stats {
		if s.sent == 0 {
			continue
		}
		r := s.residual()
		switch s.t.Role {
		case roleGateway:
			v.gw, v.gwIP = &r, s.t.Addr
		case roleISPHop:
			v.hop, v.hopIP = &r, s.t.Addr
		default:
			v.public = append(v.public, r)
		}
	}
	return v
}

func avg(v []float64) float64 {
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(max(1, len(v)))
}

func pctText(p *float64) string {
	if p == nil {
		return notMeasured
	}
	return fmt.Sprintf("%.2f%%", *p)
}

const verdictHead = "> **LAN vs. WAN Loss Isolation Verdict**: "

// lossVerdict is Python's verdict chain on the residual loss.
func lossVerdict(stats []*targetStats) string {
	v := verdictInputs(stats)
	pub := avg(v.public)
	if v.gw == nil && v.hop == nil && len(v.public) == 0 {
		return verdictHead + "⚪ **NO PING DATA** in the past 24 hours (the probe was not running or no target is enabled), so no loss verdict."
	}
	if s, ok := gatewayVerdict(v, pub); ok {
		return s
	}
	switch {
	case v.hop != nil && *v.hop >= chronicPct:
		return hopVerdict(v, pub)
	case len(v.public) > 0 && pub >= chronicPct:
		return verdictHead + fmt.Sprintf("🟡 **LOSS BEYOND THE FIRST HOPS** (%.2f%% average scattered loss to the public targets, outside own "+
			"actions and outages) while the nearer hops show little; the drops happen further out (the ISP's core, transit or the targets themselves).", pub)
	}
	return verdictHead + "🟢 **NO CHRONIC LOSS**: under 0.5% loss across monitored targets in the past 24 hours. Short bursts can still appear in the table above."
}

func hopVerdict(v verdictIn, pub float64) string {
	if pub < publicOK && *v.hop > silentPct {
		name := "ISP HOP"
		if a, err := netip.ParseAddr(v.hopIP); err == nil && a.IsPrivate() {
			name = "UPSTREAM PRIVATE ROUTER/ONT"
		}
		tail := ", but no internet target has data, so forwarding cannot be checked"
		if len(v.public) > 0 {
			tail = fmt.Sprintf(": forwarding works, because public targets average %.2f%% loss and the local gateway %s", pub, pctText(v.gw))
		}
		return verdictHead + fmt.Sprintf("🟡 **%s DOES NOT ANSWER PINGS** (%.2f%% loss to `%s`). This alone is not a fault%s. A firewall "+
			"or ICMP filter is the likely reason; this data cannot say which device applies it.", strings.ToUpper(name), *v.hop, v.hopIP, tail)
	}
	return verdictHead + fmt.Sprintf("🔴 **LOSS ON THE ACCESS LINE** (%.2f%% loss to the first ISP hop `%s`, outside own actions and "+
		"outages) while the local gateway shows %s. This points to the part between the router and the ISP's first node "+
		"(ONT/modem, fiber, or the ISP's access equipment); an ICMP rate limit on that hop would look the same, so compare with "+
		"the public targets.", *v.hop, v.hopIP, pctText(v.gw))
}

// gatewayVerdict is the chain's part on the local gateway; false when it has nothing to say.
func gatewayVerdict(v verdictIn, pub float64) (string, bool) {
	if v.gw == nil {
		return "", false
	}
	switch {
	case *v.gw > silentPct && len(v.public) == 0:
		return verdictHead + fmt.Sprintf("⚪ **THE LOCAL GATEWAY DOES NOT ANSWER PINGS** (%.2f%% to `%s`) and no internet target has data, "+
			"so whether forwarding works cannot be checked from the pings.", *v.gw, v.gwIP), true
	case *v.gw > silentPct && pub < publicOK:
		return verdictHead + fmt.Sprintf("🟡 **THE LOCAL GATEWAY DOES NOT ANSWER PINGS** (%.2f%% to `%s`) while the internet targets answer, "+
			"so forwarding works; the gateway filters ping or answers it with low priority. This is not packet loss in the local network.", *v.gw, v.gwIP), true
	case *v.gw >= chronicPct:
		return verdictHead + fmt.Sprintf("🔴 **LOSS INSIDE THE LOCAL NETWORK** (%.2f%% scattered loss to the local gateway `%s`, outside own "+
			"actions and outages). Possible causes: cabling, a switch port, Wi-Fi, or the router being too busy to answer pings; "+
			"check the cable and compare with a wired device.", *v.gw, v.gwIP), true
	}
	return "", false
}
