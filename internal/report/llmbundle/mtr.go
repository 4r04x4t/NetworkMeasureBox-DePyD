//go:build !router

package llmbundle

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Section 9: the fresh MTR as a table with Python's reading guide, and the owner's latest
// traceroute from the traceroute page.

func writeMTR(_ context.Context, in *input) ([]string, error) {
	if !in.fresh {
		return []string{"- " + notFresh}, nil
	}
	if in.act.mtrErr != nil {
		return nil, in.act.mtrErr
	}
	m := in.act.mtr
	cond := "unknown"
	if m.Loaded != nil {
		cond = map[bool]string{true: "Loaded (a speed test ran during the MTR; loss and delay are higher than idle)",
			false: "Idle (no speed test ran during the MTR)"}[*m.Loaded]
	}
	out := []string{"- **MTR Condition**: **" + cond + "**",
		fmt.Sprintf("- **Target Host**: `%s` | **Cycles**: **%d probes per hop** (~%.1f%% loss resolution)", m.Target, m.Cycles, 100/float64(max(1, m.Cycles))),
		"", "### 9.1 Multi-Sample MTR Path Telemetry (Destination: `" + m.Target.String() + "`)"}
	out = append(out, header("Hop", "Host/IP", "Loss%", "Snt", "Last", "Avg", "Best", "Wrst", "StDev")...)
	for _, h := range m.Hops {
		out = append(out, mtrRow(h))
	}
	return append(out, mtrGuide()...), nil
}

func mtrRow(h MTRHop) string {
	loss := 0.0
	if h.Sent > 0 {
		loss = float64(h.Lost) / float64(h.Sent) * 100
	}
	host, f := "???", func(float64) string { return dash }
	if h.Addr.IsValid() {
		host, f = h.Addr.String(), func(v float64) string { return fmt.Sprintf("%.1f ms", v) }
	}
	return row(fmt.Sprint(h.N), host, fmt.Sprintf("**%.1f%%**", loss), fmt.Sprint(h.Sent), f(h.Last), f(h.Avg), f(h.Best), f(h.Worst), f(h.SDev))
}

// mtrGuide is Python's reading guide for the MTR table.
func mtrGuide() []string {
	return []string{"",
		"> **Diagnostic Guidance for LLM**: Analyze the `Loss%` at each intermediate hop.",
		"> - **Hop 1 / Hop 2 Control Plane Rate-Limiting**: If high packet loss is observed at Hop 1 or Hop 2 (local gateway or " +
			"ISP first hop), but downstream hops and the final destination show 0.0% loss (and continuous ping telemetry shows 0.00% " +
			"loss), forwarding is healthy; the intermediate loss is router control plane rate-limiting, not network degradation.",
		"> - **Transit Router Rate-Limiting**: Loss appearing at intermediate transit hops (Hop 3+) that disappears on subsequent " +
			"hops is ICMP de-prioritization by core transit routers, not true data loss.",
		"> - **True Packet Loss**: True network packet loss is only confirmed when packet drop beginning at a specific hop persists " +
			"or accumulates across all subsequent downstream hops through to the final destination."}
}

// TraceHop is one hop of the owner's latest traceroute.
type TraceHop struct {
	N          int
	IP, Type   string
	RTTms      []float64
	Sent, Lost int
}

// TraceRun is the owner's latest traceroute.
type TraceRun struct {
	Target, Address string
	Started         int64
	Hops            []TraceHop
}

func writeTrace(ctx context.Context, in *input) ([]string, error) {
	if in.d.Trace == nil {
		return nil, errNoSource
	}
	t, ok := in.d.Trace(ctx)
	if !ok {
		return []string{"- No traceroute was run since the daemon started (the Traceroute page runs one)."}, nil
	}
	out := []string{"- **Target**: " + code(t.Target) + " -> " + code(t.Address) + " (run at " +
		time.UnixMilli(t.Started).UTC().Format("2006-01-02 15:04 UTC") + ")"}
	out = append(out, header("Hop", "IP Address", "Type", "Latency (RTT)", "Loss %")...)
	for _, h := range t.Hops {
		rtt := make([]string, 0, len(h.RTTms))
		for _, v := range h.RTTms {
			rtt = append(rtt, fmt.Sprintf("%.2f ms", v))
		}
		loss := 0.0
		if h.Sent > 0 {
			loss = float64(h.Lost) / float64(h.Sent) * 100
		}
		out = append(out, row(fmt.Sprint(h.N), code(orDefault(h.IP, "*")), cell(h.Type), cell(strings.Join(rtt, ", ")), fmt.Sprintf("%.1f%%", loss)))
	}
	return out, nil
}
