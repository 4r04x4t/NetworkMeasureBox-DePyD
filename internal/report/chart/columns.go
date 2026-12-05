// Package chart draws the dossier's five charts as SVG (brief R-03 4.7, part R-03a): latency
// with its min-max band, loss, jitter, speed on two axes and compliance. Geometry is integer
// only (tenths of a unit), so every architecture writes the same bytes (R03-R03). Pure: no
// I/O but the writer, no clock, no shared state. Texts come from the caller's Text function
// (keys report.chart.*), so the package holds no language.
package chart

import (
	"nmb/internal/ownaction/spans"
	"nmb/internal/report/figures"
)

// MaxColumns bounds the columns of a time chart: one per tenth of the plot's 672 units' width
// in whole units (4.7.2).
const MaxColumns = 672

const minuteMs = 60_000

// Bounds that keep every sum of a column in int64 (672 columns of up to 258 minutes of at most
// 16 targets): a minute has far fewer than maxSent requests and no round trip above maxValue µs.
const (
	maxSent  = 1 << 20
	maxValue = 1 << 32
)

func inRange(v int64) bool { return v >= 0 && v <= maxValue }

// Opt is a value that may be absent: a gap in its series, never 0.
type Opt struct {
	V  int64
	OK bool
}

// Column is one time column of whole minutes (4.7.2).
type Column struct {
	Start, End int64 // wall ms
	Gap        bool  // no line minute row in the column
	Own        bool  // entirely inside the box's own windows
	LossPm     Opt   // permille
	RTT        Opt   // µs, weighted by answered
	Min, Max   Opt   // µs: the min-max band
	Jitter     Opt   // µs, weighted by answered - 1
}

type colAcc struct {
	sent, lost          int64
	rttSum, rttW        int64
	jitSum, jitW        int64
	min, max            int64
	hasMin, hasMax, any bool
}

// Columns divides the window into at most MaxColumns columns of whole minutes and sums the line
// targets' minutes (gateway out, KF-0105) outside the own windows into each (4.7.2 V1-V4).
func Columns(w figures.Window, targets []figures.Target, minutes []figures.Minute, own spans.Spans) []Column {
	if w.End-w.Start < minuteMs {
		return nil
	}
	winMin := (w.End - w.Start + minuteMs - 1) / minuteMs
	per := (winMin + MaxColumns - 1) / MaxColumns
	colMs := per * minuteMs
	n := (w.End - w.Start + colMs - 1) / colMs
	gw := map[int64]bool{}
	for _, t := range targets {
		if t.Gateway || !t.Enabled {
			gw[t.ID] = true
		}
	}
	acc := make([]colAcc, n)
	for i := range minutes {
		m := &minutes[i]
		if !gw[m.Target] && countedMinute(w, m, own) {
			acc[(m.TS-w.Start)/colMs].add(m)
		}
	}
	out := make([]Column, n)
	for i := range out {
		c := &out[i]
		c.Start = w.Start + int64(i)*colMs
		c.End = min(c.Start+colMs, w.End)
		a := &acc[i]
		if !a.any {
			c.Gap = true
			c.Own = coveredByOwn(c.Start, c.End, own)
			continue
		}
		a.fill(c)
	}
	return out
}

// countedMinute: inside the window, outside the own windows, with sane counts.
func countedMinute(w figures.Window, m *figures.Minute, own spans.Spans) bool {
	return m.TS >= w.Start && m.TS < w.End && m.Sent >= 1 && m.Sent <= maxSent && m.Lost >= 0 && m.Lost <= m.Sent &&
		!inOwn(m.TS, own)
}

func inOwn(ts int64, own spans.Spans) bool {
	for _, s := range own {
		if ts >= s.Start && ts < s.End {
			return true
		}
	}
	return false
}

func coveredByOwn(start, end int64, own spans.Spans) bool {
	for _, s := range own {
		if s.Start <= start && s.End >= end {
			return true
		}
	}
	return false
}

// add counts one minute into the column.
func (a *colAcc) add(m *figures.Minute) {
	a.any = true
	a.sent += m.Sent
	a.lost += m.Lost
	ans := m.Sent - m.Lost
	if m.RTTAvg.OK && ans > 0 && inRange(m.RTTAvg.V) {
		a.rttSum += m.RTTAvg.V * ans
		a.rttW += ans
	}
	if m.Jitter.OK && ans > 1 && inRange(m.Jitter.V) {
		a.jitSum += m.Jitter.V * (ans - 1)
		a.jitW += ans - 1
	}
	if m.RTTMin.OK && inRange(m.RTTMin.V) && (!a.hasMin || m.RTTMin.V < a.min) {
		a.min, a.hasMin = m.RTTMin.V, true
	}
	if m.RTTMax.OK && inRange(m.RTTMax.V) && (!a.hasMax || m.RTTMax.V > a.max) {
		a.max, a.hasMax = m.RTTMax.V, true
	}
}

// fill sets the column's figures from the counted minutes.
func (a *colAcc) fill(c *Column) {
	c.LossPm = Opt{a.lost * 1000 / a.sent, true}
	if a.rttW > 0 {
		c.RTT = Opt{a.rttSum / a.rttW, true}
	}
	if a.jitW > 0 {
		c.Jitter = Opt{a.jitSum / a.jitW, true}
	}
	if a.hasMin && a.hasMax {
		c.Min, c.Max = Opt{a.min, true}, Opt{a.max, true}
	}
}
