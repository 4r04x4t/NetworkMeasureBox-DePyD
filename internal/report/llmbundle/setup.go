//go:build !router

package llmbundle

import (
	"context"
	"regexp"
	"time"

	"nmb/internal/report/figures"
)

// The setup words of the bundle (English, as Python's setup_texts "en"); the codes are the
// store's (store.BoxMode, UplinkKind, ISPPath, SetupSource).

func modeWords() map[string]string {
	return map[string]string{
		"standalone": "Standalone Probe (client on an existing network)",
		"mode_a":     "Active Gateway / Router (NAT & DHCP Master)",
		"mode_b":     "Passive Inline Transparent Bridge",
	}
}

func linkWords() map[string]string {
	return map[string]string{"ethernet": "Ethernet", "pppoe": "PPPoE", "wifi": "Wi-Fi", "usb": "USB modem / tethering",
		"bridge": "Bridge", "passthrough": "Passthrough", "lag": "Link aggregation"}
}

func pathWords() map[string]string {
	return map[string]string{"direct_pppoe": "Direct (the box dials PPPoE)", "direct_public": "Direct (public address on the box)",
		"direct_cgnat": "Direct (carrier-grade NAT address)", "behind_router": "Behind another router"}
}

func sourceWords() map[string]string {
	return map[string]string{"recorded": "recorded", "changed": "setup changed during the test", "derived": "reconstructed"}
}

// word is a code's words; an unknown or empty code is "unknown".
func word(m map[string]string, code string) string {
	if w, ok := m[code]; ok {
		return w
	}
	return "unknown"
}

const minuteLayout = "2006-01-02 15:04"

func utcMinute(ms int64) string { return time.UnixMilli(ms).UTC().Format(minuteLayout) }

// deploymentLine is the mode the box runs in now and the configured one beside it ("auto"
// resolves to standalone or router mode).
func deploymentLine(in *input) string {
	conf := in.set.value("network", "mode")
	if conf == "" {
		conf = "not set"
	}
	active := in.hist.ActiveMode
	if w, ok := modeWords()[active]; ok {
		return "- **Deployment Mode**: " + w + " (active: " + code(active) + "; configured: " + code(conf) + ")"
	}
	return "- **Deployment Mode**: unknown (no active mode recorded; configured: " + code(conf) + ")"
}

// ifaceName keeps an interface name to its characters, never anything else.
var ifaceForm = regexp.MustCompile(`[^\w.:@-]`)

// currentSetupLine is the link the box measures through now and its path to the ISP.
func currentSetupLine(in *input) string {
	n := len(in.hist.Setups)
	if n == 0 {
		return "- **Measuring Link**: unknown (no setup recorded yet) | **Path to the ISP**: unknown"
	}
	s := in.hist.Setups[n-1]
	via := ""
	if name := ifaceForm.ReplaceAllString(s.Iface, ""); name != "" {
		via = " via " + code(name[:min(len(name), 32)])
	}
	return "- **Measuring Link**: " + word(linkWords(), s.Uplink) + via + " | **Path to the ISP**: " +
		word(pathWords(), s.ISPPath) + " (since " + utcMinute(s.TS) + " UTC, " + word(sourceWords(), s.Source) + ")"
}

// period is one span of one setup.
type period struct {
	start, end int64
	s          SetupRow
}

func sameSetup(a, b SetupRow) bool {
	return a.Mode == b.Mode && a.Uplink == b.Uplink && a.ISPPath == b.ISPPath
}

// setupPeriods are the rows as spans in [from, to]: each row lasts until the next; neighbours of
// the same setup whose gap is under figures.SetupGapMs are joined.
func setupPeriods(rows []SetupRow, from, to int64) []period {
	var out []period
	for i, r := range rows {
		end := to
		if i+1 < len(rows) {
			end = rows[i+1].TS
		}
		p := period{max(r.TS, from), min(end, to), r}
		if p.end <= p.start {
			continue
		}
		last := len(out) - 1
		if last >= 0 && sameSetup(out[last].s, r) && p.start-out[last].end < figures.SetupGapMs {
			out[last].end = p.end
			continue
		}
		out = append(out, p)
	}
	return out
}

func writeSetupPeriods(_ context.Context, in *input) ([]string, error) {
	if in.histErr != nil {
		return nil, in.histErr
	}
	ps := setupPeriods(in.hist.Setups, in.now.Add(-Window).UnixMilli(), in.now.UnixMilli())
	if len(ps) == 0 {
		return []string{"- No measurement setup was recorded in the past 24 hours."}, nil
	}
	out := header("From (UTC)", "To (UTC)", "Mode", "Link", "Path to the ISP", "Source")
	behind := false
	for _, p := range ps {
		behind = behind || p.s.ISPPath == "behind_router"
		out = append(out, row(code(utcMinute(p.start)), code(utcMinute(p.end)), word(modeWords(), p.s.Mode),
			word(linkWords(), p.s.Uplink), word(pathWords(), p.s.ISPPath), word(sourceWords(), p.s.Source)))
	}
	if behind {
		out = append(out, "> At least one period measured behind another router: that router's own load, Wi-Fi and "+
			"queues are part of these figures, not only the ISP's line.")
	}
	return out, nil
}
