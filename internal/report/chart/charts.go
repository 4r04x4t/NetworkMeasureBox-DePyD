package chart

import (
	"io"

	"nmb/internal/report/figures"
)

// series picks one value of a column.
type series func(c *Column) Opt

// timeChart is the common frame of the latency, loss and jitter charts.
func timeChart(o *out, w figures.Window, f Format, unit string, cols []Column, bands []Band, top int64) plot {
	p := plot{start: w.Start, end: w.End, ymax: nice(top, floorOf(unit))}
	o.valueAxis(p, f, unit, false)
	o.gaps(p, f, cols)
	o.bands(p, f, bands)
	o.timeAxis(p, f)
	return p
}

func measured(cols []Column, s series) bool {
	for i := range cols {
		if s(&cols[i]).OK {
			return true
		}
	}
	return false
}

// lineChart draws a series as curves broken at every column without a point.
func lineChart(wr io.Writer, class, key string, w figures.Window, f Format, cols []Column, bands []Band, s series, band bool) error {
	o := newOut(wr)
	o.open(class, f.Text(key+".title"), f.Text(key+".desc"))
	if w.End <= w.Start || !measured(cols, s) {
		o.empty(f, key+".empty")
		o.close()
		return o.done()
	}
	top := int64(0)
	for i := range cols {
		if v := s(&cols[i]); v.OK {
			top = max(top, v.V)
		}
		if band && cols[i].Max.OK {
			top = max(top, cols[i].Max.V)
		}
	}
	p := timeChart(o, w, f, UnitMs, cols, bands, top)
	var runs [][]pt
	var titles [][]string
	var run []pt
	var tl []string
	flush := func() {
		if len(run) > 0 {
			runs, titles = append(runs, run), append(titles, tl)
			run, tl = nil, nil
		}
	}
	for i := range cols {
		c := &cols[i]
		if band && c.Min.OK && c.Max.OK {
			x1, x2 := p.x(c.Start), p.x(c.End)
			y1, y2 := p.y(c.Max.V), p.y(c.Min.V)
			o.rect("minmax", x1, y1, x2-x1, y2-y1, f.Time(c.Start, true)+": "+f.Value(c.Min.V, UnitMs)+" – "+f.Value(c.Max.V, UnitMs))
		}
		v := s(c)
		if !v.OK {
			flush()
			continue
		}
		run = append(run, pt{p.x(c.Start + (c.End-c.Start)/2), p.y(v.V)})
		tl = append(tl, f.Time(c.Start, true)+": "+f.Value(v.V, UnitMs))
	}
	flush()
	o.curve("series", runs, titles)
	o.close()
	return o.done()
}

// Latency is the mean round trip per column with the min-max band (4.7.2).
func Latency(wr io.Writer, w figures.Window, f Format, cols []Column, bands []Band) error {
	return lineChart(wr, "latency", "report.chart.latency", w, f, cols, bands, func(c *Column) Opt { return c.RTT }, true)
}

// Jitter is the weighted jitter per column (4.7.2).
func Jitter(wr io.Writer, w figures.Window, f Format, cols []Column, bands []Band) error {
	return lineChart(wr, "jitter", "report.chart.jitter", w, f, cols, bands, func(c *Column) Opt { return c.Jitter }, false)
}

// Loss is a bar per measured column at its time; a gap column is a gap band, never a 0 bar.
func Loss(wr io.Writer, w figures.Window, f Format, cols []Column, bands []Band) error {
	o := newOut(wr)
	key := "report.chart.loss"
	o.open("loss", f.Text(key+".title"), f.Text(key+".desc"))
	s := func(c *Column) Opt { return c.LossPm }
	if w.End <= w.Start || !measured(cols, s) {
		o.empty(f, key+".empty")
		o.close()
		return o.done()
	}
	top := int64(0)
	for i := range cols {
		if v := cols[i].LossPm; v.OK {
			top = max(top, v.V)
		}
	}
	p := timeChart(o, w, f, UnitPct, cols, bands, top)
	for i := range cols {
		c := &cols[i]
		if !c.LossPm.OK {
			continue
		}
		x1, x2 := p.x(c.Start), p.x(c.End)
		y := p.y(c.LossPm.V)
		o.rect("bar", x1, y, x2-x1, bottom10-y, f.Time(c.Start, true)+": "+f.Value(c.LossPm.V, UnitPct))
	}
	o.close()
	return o.done()
}

// SpeedPoint is one completed line test: download and upload in bit/s, its idle latency in µs.
type SpeedPoint struct {
	TS       int64
	Down, Up Opt
	Ping     Opt
}

// Contract are the set speeds in bit/s (0: not set).
type Contract struct {
	OfferedDown, OfferedUp, GuaranteedDown, GuaranteedUp int64
}

// Speed is a dot per test (download a circle, upload a square), the left axis in Mbit/s, the
// right axis in ms with each test's idle latency as a small mark, and a line for every set
// contract speed (4.7.2 Speed).
func Speed(wr io.Writer, w figures.Window, f Format, tests []SpeedPoint, c Contract, bands []Band) error {
	o := newOut(wr)
	key := "report.chart.speed"
	o.open("speed", f.Text(key+".title"), f.Text(key+".desc"))
	top, ptop, seen := max(c.OfferedDown, c.OfferedUp, c.GuaranteedDown, c.GuaranteedUp), int64(0), false
	for _, t := range tests {
		if t.Down.OK {
			top, seen = max(top, t.Down.V), true
		}
		if t.Up.OK {
			top, seen = max(top, t.Up.V), true
		}
		if t.Ping.OK {
			ptop = max(ptop, t.Ping.V)
		}
	}
	if w.End <= w.Start || !seen {
		o.empty(f, key+".empty")
		o.close()
		return o.done()
	}
	p := plot{start: w.Start, end: w.End, ymax: nice(top, floorOf(UnitMbps))}
	pp := plot{start: w.Start, end: w.End, ymax: nice(ptop, floorOf(UnitMs))}
	o.valueAxis(p, f, UnitMbps, false)
	o.valueAxis(pp, f, UnitMs, true)
	o.bands(p, f, bands)
	o.timeAxis(p, f)
	o.contract(p, f, c)
	for _, t := range tests {
		x := p.x(t.TS)
		if t.Ping.OK {
			y := pp.y(t.Ping.V)
			o.line("ping", x-20, y, x+20, y, f.Time(t.TS, true)+": "+f.Value(t.Ping.V, UnitMs))
		}
		if t.Down.OK {
			o.mark("down", false, x, p.y(t.Down.V), f.Time(t.TS, true)+": "+f.Text("report.chart.down")+" "+f.Value(t.Down.V, UnitMbps))
		}
		if t.Up.OK {
			o.mark("up", true, x, p.y(t.Up.V), f.Time(t.TS, true)+": "+f.Text("report.chart.up")+" "+f.Value(t.Up.V, UnitMbps))
		}
	}
	o.close()
	return o.done()
}

// contract draws a line for every set contract speed.
func (o *out) contract(p plot, f Format, c Contract) {
	for _, l := range []struct {
		v     int64
		class string
		key   string
	}{{c.OfferedDown, "contract down offered", "offered_down"}, {c.GuaranteedDown, "contract down guaranteed", "guaranteed_down"},
		{c.OfferedUp, "contract up offered", "offered_up"}, {c.GuaranteedUp, "contract up guaranteed", "guaranteed_up"}} {
		if l.v > 0 {
			y := p.y(l.v)
			o.line(l.class, left10, y, right10, y, f.Text("report.chart.contract."+l.key)+": "+f.Value(l.v, UnitMbps))
		}
	}
}

// Judgements of one direction of a test (R-01's; never a threshold of the chart's own).
const (
	Met       = "met"
	NotMet    = "not_met"
	NotJudged = "not_judged"
)

// SharePoint is one judged direction of a line test: its share of the offered speed (permille).
type SharePoint struct {
	TS        int64
	Up        bool
	SharePm   int64
	Judgement string
}

// complianceTop is the top of the compliance chart: 150 %; a higher share is drawn at the top
// with an arrow mark and its value in the title.
const complianceTop = 1500

// Compliance is each judged test's share of the offered speed per direction, a line at 100 %
// and one at the required level R-01 used (requiredPm), the point's class from its judgement.
func Compliance(wr io.Writer, w figures.Window, f Format, pts []SharePoint, requiredPm int64, bands []Band) error {
	o := newOut(wr)
	key := "report.chart.compliance"
	o.open("compliance", f.Text(key+".title"), f.Text(key+".desc"))
	if w.End <= w.Start || len(pts) == 0 {
		o.empty(f, key+".empty")
		o.close()
		return o.done()
	}
	p := plot{start: w.Start, end: w.End, ymax: complianceTop}
	o.valueAxis(p, f, UnitPct, false)
	o.bands(p, f, bands)
	o.timeAxis(p, f)
	y := p.y(1000)
	o.line("level full", left10, y, right10, y, f.Text("report.chart.level.full"))
	if requiredPm > 0 && requiredPm <= complianceTop {
		y = p.y(requiredPm)
		o.line("level required", left10, y, right10, y, f.Text("report.chart.level.required")+": "+f.Value(requiredPm, UnitPct))
	}
	for _, s := range pts {
		class := "share " + judgementClass(s.Judgement)
		dir := "report.chart.down"
		if s.Up {
			dir = "report.chart.up"
		}
		title := f.Time(s.TS, true) + ": " + f.Text(dir) + " " + f.Value(s.SharePm, UnitPct) + " (" + f.Text("report.chart.judgement."+judgementClass(s.Judgement)) + ")"
		x := p.x(s.TS)
		if s.SharePm > complianceTop {
			o.s(`<path class="`, class, ` above" d="M`)
			o.n(x - 30)
			o.s(" ")
			o.n(top10 + 50)
			o.s(" L")
			o.n(x)
			o.s(" ")
			o.n(top10)
			o.s(" L")
			o.n(x + 30)
			o.s(" ")
			o.n(top10 + 50)
			o.s(` Z"><title>`)
			o.t(title)
			o.s(`</title></path>`)
			continue
		}
		o.mark(class, s.Up, x, p.y(s.SharePm), title)
	}
	o.close()
	return o.done()
}

func judgementClass(j string) string {
	switch j {
	case Met, NotMet:
		return j
	}
	return NotJudged
}
