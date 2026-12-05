//go:build !router

package llmbundle

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"nmb/internal/speedstore"
)

// Sections 7.1 and 7.2: the last runs with their setup, and each engine's spread over the
// window with percentiles (Python's _speed_statistics and _percentile).

// percentile is the nearest-rank value of sorted values at pct (Python's rounding rule).
func percentile(sorted []float64, pct float64) float64 {
	i := int(pct/100*float64(len(sorted)-1) + 0.5)
	return sorted[min(len(sorted)-1, max(i, 0))]
}

func writeRecentSpeeds(_ context.Context, in *input) ([]string, error) {
	if in.histErr != nil {
		return nil, in.histErr
	}
	rows := in.hist.Speeds
	if len(rows) == 0 {
		return []string{"- *No prior speedtest runs recorded.*"}, nil
	}
	out := header("Timestamp (UTC)", "Engine", "Status", "Down (Mbps)", "Up (Mbps)", "Latency (RTT)", "Bufferbloat",
		"Single-Core Peak", "Mode", "Link", "Path")
	for i := len(rows) - 1; i >= max(0, len(rows)-recentRuns); i-- {
		out = append(out, recentRow(rows[i]))
	}
	return out, nil
}

func recentRow(s speedstore.Row) string {
	ok := s.Status == statusOK
	d, u, lat := dash, dash, dash
	if ok {
		d, u, lat = orDash(s.DownBps, mbps(s.DownBps, 1)), orDash(s.UpBps, mbps(s.UpBps, 1)), orDash(s.PingUs, ms(s.PingUs, 1))
	}
	st := s.Status
	if isLAN(s) {
		st += " (LAN)"
	}
	bb := notMeasured
	if s.BufferbloatGrade != nil && s.BufferbloatDeltaMs != nil && s.Engine != engineRTR {
		bb = fmt.Sprintf("+%.1f ms (%s)", *s.BufferbloatDeltaMs, cell(*s.BufferbloatGrade))
	}
	cpu := dash
	if c, has := cpuOf(s); has {
		cpu = fmt.Sprintf("%.0f%% (%s)", *c.Core, cell(c.CoreName))
	}
	mode := word(modeWords(), str(s.BoxMode))
	if src := str(s.SetupSource); src == "changed" || src == "derived" {
		mode += " (" + word(sourceWords(), src) + ")"
	}
	return row(code(time.UnixMilli(s.TS).UTC().Format("01-02 15:04")), code(s.Engine), cell(st), "**"+d+"**", "**"+u+"**", lat,
		bb, cpu, mode, word(linkWords(), str(s.UplinkKind)), word(pathWords(), str(s.ISPPath)))
}

func orDash(p *int64, s string) string {
	if p == nil {
		return dash
	}
	return s
}

// engineStats is one engine's results in the window.
type engineStats struct {
	down, up  []float64
	ok, other int
}

// speedSpread groups the window's rows by engine (LAN tests apart).
func speedSpread(rows []speedstore.Row, from int64) map[string]*engineStats {
	out := map[string]*engineStats{}
	for _, r := range rows {
		if r.TS < from {
			continue
		}
		name := orDefault(r.Engine, "unknown")
		if isLAN(r) {
			name += " (LAN)"
		}
		e := out[name]
		if e == nil {
			e = &engineStats{}
			out[name] = e
		}
		if r.Status != statusOK || (r.DownBps == nil && r.UpBps == nil) {
			e.other++
			continue
		}
		e.ok++
		if r.DownBps != nil {
			e.down = append(e.down, float64(*r.DownBps)/mbit)
		}
		if r.UpBps != nil {
			e.up = append(e.up, float64(*r.UpBps)/mbit)
		}
	}
	return out
}

func writeSpeedStats(_ context.Context, in *input) ([]string, error) {
	if in.histErr != nil {
		return nil, in.histErr
	}
	spread := speedSpread(in.hist.Speeds, in.now.Add(-Window).UnixMilli())
	if len(spread) == 0 {
		return []string{"- *No speed tests in the last 24 hours.*"}, nil
	}
	out := header("Engine", "OK", "Failed/Deferred", "Down P5", "Down Median", "Down P95", "Up Median")
	for _, name := range slices.Sorted(maps.Keys(spread)) {
		e := spread[name]
		slices.Sort(e.down)
		slices.Sort(e.up)
		up := dash
		if len(e.up) > 0 {
			up = fmt.Sprintf("%.0f", percentile(e.up, 50))
		}
		p5, p50, p95 := dash, dash, dash
		if len(e.down) > 0 {
			p5, p50, p95 = fmt.Sprintf("%.0f", percentile(e.down, 5)), fmt.Sprintf("%.0f", percentile(e.down, 50)), fmt.Sprintf("%.0f", percentile(e.down, 95))
		}
		out = append(out, row(code(name), fmt.Sprint(e.ok), fmt.Sprint(e.other), p5, p50, p95, up))
	}
	return append(out, "> A single-core peak near 100% during tests means the CPU may be limiting the result, so compare "+
		"it with the engine spread above before blaming the line."), nil
}
