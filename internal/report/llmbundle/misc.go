//go:build !router

package llmbundle

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Sections 10, 11, 12, 14 and 14.1, and the services in the head.

const (
	maxDevices   = 25
	maxEvents    = 40
	maxWarnings  = 15
	warnKeyLen   = 140
	engineIperf3 = "iperf3"
)

func writeLANWAN(_ context.Context, in *input) ([]string, error) {
	ip := "<DEVICE_IP>"
	for _, l := range in.links {
		if v := v4Of(l); l.Name == measuringIface(in) && len(v) > 0 {
			ip = v[0].Addr().String()
		}
	}
	out := []string{"- **Run from a LAN client** (when the box's iPerf3 server is switched on): `iperf3 -c " + ip + " -P 4`",
		"> Illustrative only, not a measurement: a LAN iPerf result near line rate together with a much lower WAN speed test " +
			"points away from the local network and towards the access line or gateway."}
	for i := len(in.hist.Speeds) - 1; i >= 0; i-- {
		if r := in.hist.Speeds[i]; r.Engine == engineIperf3 {
			out = append(out, "", "### 10.1 Latest Recorded iPerf3 Test")
			out = append(out, header("Timestamp (UTC)", "Engine", "Status", "Down (Mbps)", "Up (Mbps)", "Latency (RTT)", "Bufferbloat",
				"Single-Core Peak", "Mode", "Link", "Path")...)
			return append(out, recentRow(r)), nil
		}
	}
	return out, nil
}

func writeQdisc(context.Context, *input) ([]string, error) {
	return []string{"- not applicable: NMB does not shape traffic itself, and the daemon reads no queue disciplines (Python ran `tc`; it was informational)."}, nil
}

func writeDevices(ctx context.Context, in *input) ([]string, error) {
	if in.d.Devices == nil {
		return nil, errNoSource
	}
	devs, err := in.d.Devices(ctx)
	if err != nil {
		return nil, err
	}
	by := map[string]*mergedDevice{}
	for _, d := range devs {
		key := orDefault(d.MAC, d.IP)
		m := by[key]
		if m == nil {
			m = &mergedDevice{Device: d, links: map[string]bool{}}
			by[key] = m
		}
		m.ips = append(m.ips, d.IP)
		m.links[orDefault(d.Link, dash)] = true
	}
	out := []string{fmt.Sprintf("- Unique devices by MAC address: **%d**", len(by))}
	out = append(out, header("Addresses", "MAC Address", "Vendor", "Hostname", "Seen On")...)
	for i, k := range slices.Sorted(maps.Keys(by)) {
		if i == maxDevices {
			break
		}
		m := by[k]
		out = append(out, row(cell(strings.Join(m.ips, ", ")), code(m.MAC), cell(m.Vendor), cell(m.Name),
			cell(strings.Join(slices.Sorted(maps.Keys(m.links)), ", "))))
	}
	return out, nil
}

type mergedDevice struct {
	Device
	ips   []string
	links map[string]bool
}

func writeEvents(_ context.Context, in *input) ([]string, error) {
	if in.histErr != nil {
		return nil, in.histErr
	}
	out := []string{"> `own_action_*`, `mode_change*`: the box itself changed its network setup (mode change, update, restart). " +
		"An outage in such a window is the box's own, not the line's."}
	out = append(out, header("Timestamp", "Severity", "Source", "Kind", "Detail")...)
	if len(in.hist.Events) == 0 {
		return append(out, row("--", "**INFO**", "`nmb`", "`all_clear`", "No warnings, outages or own actions recorded.")), nil
	}
	for i, e := range in.hist.Events {
		if i == maxEvents {
			break
		}
		out = append(out, row(time.UnixMilli(e.TS).UTC().Format("2006-01-02 15:04:05 UTC"), "**"+strings.ToUpper(cell(e.Severity))+"**",
			code(e.Source), code(e.Kind), cell(e.Detail)))
	}
	return out, nil
}

// digits are collapsed so that one warning with changing numbers is counted as one.
var digits = regexp.MustCompile(`\d+`)

func writeWarnings(ctx context.Context, in *input) ([]string, error) {
	if in.d.Warnings == nil {
		return nil, errNoSource
	}
	counts := map[string]int{}
	for _, l := range in.d.Warnings(ctx) {
		k := digits.ReplaceAllString(flat(l), "#")
		counts[k[:min(len(k), warnKeyLen)]]++
	}
	if len(counts) == 0 {
		return []string{"- *No warnings recorded in the services' logs.*"}, nil
	}
	keys := slices.SortedFunc(maps.Keys(counts), func(a, b string) int {
		if counts[a] != counts[b] {
			return counts[b] - counts[a]
		}
		return strings.Compare(a, b)
	})
	var out []string
	for _, k := range keys[:min(len(keys), maxWarnings)] {
		out = append(out, fmt.Sprintf("- %dx %s", counts[k], code(k)))
	}
	return out, nil
}

// servicesLine is each service's state, sorted by name.
func servicesLine(ctx context.Context, in *input) string {
	if in.d.Services == nil {
		return "N/A"
	}
	s := in.d.Services(ctx)
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(s)) {
		parts = append(parts, code(k)+": "+cell(s[k]))
	}
	return orDefault(strings.Join(parts, ", "), "N/A")
}
