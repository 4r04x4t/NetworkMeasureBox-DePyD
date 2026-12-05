//go:build !router

package llmbundle

import (
	"fmt"
	"strconv"

	"nmb/internal/ownaction/spans"
)

// The loss pattern of each target (Python's _get_loss_pattern_telemetry and _explained_windows,
// fix of 2026-11-10): lost pings are grouped into runs, and runs inside the box's own actions or
// around recorded outages are explained. The verdict uses only the residual loss, so a few
// bursts of the box's own mode changes do not read as a fault of the local network.

const (
	defaultIntervalMs = 500
	runGapFactor      = 3       // a gap of up to 3 intervals keeps a run going
	longRun           = 6       // a run of at least 6 lost pings is a burst
	streakBurst       = 20      // a longest streak from here is a burst pattern
	silentShare       = 0.90    // over 90 % lost: the target does not answer pings
	outageMargin      = 30_000  // ms around a recorded outage
	ownMaxOpen        = 1800000 // ms an open own action counts at most
)

// lossPattern is one target's runs and residual loss.
type lossPattern struct {
	maxStreak     int // 0: not measured (silent target)
	pattern       string
	residualPct   float64
	runs, explain int
}

// explainedWindows are the box's own actions and the recorded outages with a margin, merged.
func explainedWindows(h History, from, to int64) spans.Spans {
	var rows []spans.Row
	for _, a := range h.OwnActions {
		rows = append(rows, spans.Row{Start: a.Start, End: a.End, Open: a.End == 0, MaxOpen: ownMaxOpen})
	}
	own, err := spans.Compute(rows, nil, spans.Boundary{}, from, to, spans.DefaultConfig())
	if err != nil {
		own = nil
	}
	all := append([]spans.Span(nil), own...)
	for _, o := range h.Outages {
		end := o.End
		if end == 0 {
			end = to
		}
		all = append(all, spans.Span{Start: o.Start - outageMargin, End: end + outageMargin})
	}
	return spans.Merge(all)
}

// run is a stretch of lost pings.
type run struct {
	start, end int64
	n          int
}

// runsOf groups the lost send times (oldest first) into runs.
func runsOf(lost []int64, interval int64) []run {
	var out []run
	for _, ts := range lost {
		if n := len(out); n > 0 && ts-out[n-1].end <= interval*runGapFactor {
			out[n-1].end = ts
			out[n-1].n++
			continue
		}
		out = append(out, run{ts, ts, 1})
	}
	return out
}

// patternOf computes one target's loss pattern from its counts and lost samples.
func patternOf(sent, lost int64, lostTS []int64, win spans.Spans, from, to, interval int64) lossPattern {
	if sent > 0 && float64(lost)/float64(sent) > silentShare {
		return lossPattern{pattern: "does not answer pings (ICMP filtered or a placeholder address)",
			residualPct: float64(lost) / float64(sent) * 100}
	}
	runs := runsOf(lostTS, interval)
	in := func(r run) bool { return spans.Contains(win, r.start) || spans.Contains(win, r.end) }
	p := lossPattern{}
	residualLost, long := 0, 0
	for _, r := range runs {
		p.maxStreak = max(p.maxStreak, r.n)
		if r.n >= longRun {
			long++
			if in(r) {
				p.explain++
			}
		}
		if !in(r) {
			residualLost += r.n
		}
	}
	p.runs = long
	winMs := spans.Length(clip(win, from, to))
	residualSent := max(1, sent-winMs/max(1, interval))
	p.residualPct = float64(residualLost) / float64(residualSent) * 100
	p.pattern = patternText(p, len(runs), residualLost, interval)
	return p
}

func clip(win spans.Spans, from, to int64) []spans.Span {
	var out []spans.Span
	for _, s := range win {
		if s.End > from && s.Start < to {
			out = append(out, spans.Span{Start: max(s.Start, from), End: min(s.End, to)})
		}
	}
	return out
}

func patternText(p lossPattern, runs, residualLost int, interval int64) string {
	secs := float64(p.maxStreak) * float64(interval) / 1000
	switch {
	case runs == 0:
		return "Pristine delivery"
	case p.runs > 0 && p.explain == p.runs && residualLost <= runGapFactor*max(1, runs-p.runs):
		return fmt.Sprintf("%d burst(s), the longest ~%.0fs, all during the box's own actions or recorded outages", p.runs, secs)
	case p.maxStreak >= streakBurst:
		return fmt.Sprintf("%d burst(s), the longest ~%.0fs; %d of them during the box's own actions or recorded outages", p.runs, secs, p.explain)
	case p.maxStreak >= longRun:
		return fmt.Sprintf("Micro-outage clusters (~%.0fs duration)", secs)
	}
	return "Scattered single drops"
}

// interval is [probe] ping_interval_ms, else the default.
func interval(in *input) int64 {
	v, err := strconv.ParseInt(in.set.value("probe", "ping_interval_ms"), 10, 64)
	if err != nil || v <= 0 {
		return defaultIntervalMs
	}
	return v
}
