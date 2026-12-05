//go:build !router

package llmbundle

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"time"

	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

// Section 7 (Python's latest speed test, the last five runs and _speed_statistics): values that
// were not measured stay "not measured", never 0. A test against a server on the local network
// measured the home network and is shown apart.

const (
	recentRuns = 5
	engineRTR  = "rtr"
	statusOK   = "ok"
	mbit       = 1e6
)

// localHost is C-05's rule for the scope: a private, loopback or link-local address.
func localHost(h string) bool {
	a, err := netip.ParseAddr(h)
	return err == nil && (a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast())
}

func isLAN(r speedstore.Row) bool { return statuscode.ScopeOf(r, localHost) == statuscode.ScopeLAN }

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// mbps is bit/s as Mbit/s with prec decimals; nil not measured.
func mbps(p *int64, prec int) string {
	if p == nil {
		return notMeasured
	}
	return fmt.Sprintf("%.*f Mbps", prec, float64(*p)/mbit)
}

// latestLine is the newest ok test of the line (not a LAN test); false when there is none.
func latestLine(rows []speedstore.Row) (speedstore.Row, bool) {
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Status == statusOK && !isLAN(rows[i]) {
			return rows[i], true
		}
	}
	return speedstore.Row{}, false
}

// contract is one [isp] figure in Mbit/s; 0 not set.
func contract(in *input, key string) float64 {
	v, err := strconv.ParseFloat(in.set.value("isp", key), 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

func pctOf(p *int64, c float64) string {
	if p == nil || c <= 0 {
		return ""
	}
	return fmt.Sprintf(" (**%.1f%%** of ISP offered %.0f Mbps)", float64(*p)/mbit/c*100, c)
}

func writeSpeed(_ context.Context, in *input) ([]string, error) {
	if in.histErr != nil {
		return nil, in.histErr
	}
	r, ok := latestLine(in.hist.Speeds)
	if !ok {
		return []string{"- No speedtest results recorded yet."}, nil
	}
	cd, cu := contract(in, "contract_down_mbps"), contract(in, "contract_up_mbps")
	gd, gu := contract(in, "guaranteed_down_mbps"), contract(in, "guaranteed_up_mbps")
	out := []string{"- **Timestamp**: " + time.UnixMilli(r.TS).UTC().Format("2006-01-02 15:04:05 UTC"),
		"- **Engine**: " + code(r.Engine) + " | **Trigger**: " + code(r.Trigger),
		"- **Bound Interface & Source IP**: " + code(orDefault(str(r.BoundIface), "not recorded")+" ("+orDefault(str(r.BoundIP), "not recorded")+")"),
		"- **Target Server**: " + cell(str(r.ServerName)) + " (" + cell(str(r.ServerHost)) + ")",
		"- **Server Location**: " + cell(str(r.ServerLocation)),
		"- **Download Speed**: " + bold(mbps(r.DownBps, 2)) + pctOf(r.DownBps, cd),
		"- **Upload Speed**: " + bold(mbps(r.UpBps, 2)) + pctOf(r.UpBps, cu),
		bufferbloatLine(r), cpuLine(r),
		"- **ISP Contracted (Offered) Plan**: " + planText(cd, cu),
		"- **ISP Guaranteed Minimum Plan**: " + planText(gd, gu),
		"- **Base Latency (RTT)**: **" + usText(r.PingUs) + "** (Jitter: " + usText(r.JitterUs) + ")",
		"- **Client Public IPv4 (this test)**: " + code(orDefault(str(r.ClientIP), "not recorded")),
		"- **Client Public IPv6 (this test)**: " + code(orDefault(str(r.ClientIPv6), "not recorded")),
		"- **ISP (as the engine named it)**: " + cell(str(r.ISPName))}
	if r.Retransmits != nil || r.TCPWindow != nil {
		re := "not reported"
		if r.Retransmits != nil {
			re = strconv.FormatInt(*r.Retransmits, 10)
		}
		out = append(out, "- **TCP Retransmissions**: "+code(re)+" | **TCP Window**: "+code(orDefault(str(r.TCPWindow), "not reported")))
	}
	return append(out, visibilityLines(in)...), nil
}

func bold(s string) string {
	if s == notMeasured {
		return s
	}
	return "**" + s + "**"
}

func planText(d, u float64) string {
	if d == 0 && u == 0 {
		return "not set"
	}
	return fmt.Sprintf("%.0f Mbps Down / %.0f Mbps Up", d, u)
}

// usText is microseconds as milliseconds; nil not measured.
func usText(p *int64) string {
	if p == nil {
		return notMeasured
	}
	return fmt.Sprintf("%.2f ms", float64(*p)/1000)
}

// bufferbloatLine: older RTR rows hold a constant estimate (ping + 15 ms), never a measurement.
func bufferbloatLine(r speedstore.Row) string {
	idle := usText(r.PingUs)
	if r.Engine == engineRTR || r.BufferbloatGrade == nil || r.BufferbloatDeltaMs == nil {
		return "- **Loaded Latency (Bufferbloat)**: Idle RTT: " + idle + " (loaded latency not sampled for " + code(r.Engine) + ")"
	}
	s := fmt.Sprintf("- **Loaded Latency (Bufferbloat)**: **+%.2f ms** (Grade %s) | Idle RTT: %s", *r.BufferbloatDeltaMs, cell(*r.BufferbloatGrade), idle)
	if r.DownLoadedLatMs != nil || r.UpLoadedLatMs != nil {
		s += " (Download Loaded: " + fms(r.DownLoadedLatMs) + ", Upload Loaded: " + fms(r.UpLoadedLatMs) + ")"
	}
	return s
}

func fms(p *float64) string {
	if p == nil {
		return dash
	}
	return fmt.Sprintf("%.2f ms", *p)
}

// measurementCPU is the raw result's measurement_cpu member (Python's raw_json), when there.
type measurementCPU struct {
	Peak     *float64 `json:"peak_cpu_pct"`
	Core     *float64 `json:"single_core_max_pct"`
	CoreName string   `json:"single_core_name"`
}

func cpuOf(r speedstore.Row) (measurementCPU, bool) {
	var raw struct {
		CPU *measurementCPU `json:"measurement_cpu"`
	}
	if r.RawJSON == nil || len(*r.RawJSON) > fileMax || json.Unmarshal([]byte(*r.RawJSON), &raw) != nil || raw.CPU == nil {
		return measurementCPU{}, false
	}
	return *raw.CPU, raw.CPU.Core != nil
}

func cpuLine(r speedstore.Row) string {
	if c, ok := cpuOf(r); ok {
		return fmt.Sprintf("- **Measurement CPU Peak**: single-core max **%.0f%%** on %s", *c.Core, cell(c.CoreName))
	}
	if r.CPUPeakPct != nil {
		return fmt.Sprintf("- **Measurement CPU Peak**: **%.0f%%**", *r.CPUPeakPct)
	}
	return "- **Measurement CPU Peak**: " + notMeasured
}

// visibilityLines say whether other devices' traffic is seen (the traffic gate).
func visibilityLines(in *input) []string {
	notes := map[string]string{
		"inline": "Other devices' traffic passes through this box and is checked before and during scheduled tests.",
		"router": "Other devices' traffic is read from the router's UPnP counters, before and during scheduled tests.",
		"none":   "WARNING: other devices' traffic is not visible here, so scheduled speed tests do not run; ping continues.",
	}
	if n, ok := notes[in.hist.Visibility]; ok {
		return []string{"", "- **Traffic Visibility**: " + n}
	}
	return nil
}
