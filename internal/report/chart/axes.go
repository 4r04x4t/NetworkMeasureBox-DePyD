package chart

// Band is a span drawn across the plot: an ISP outage, the box's own outage or a captive-portal
// period (4.7.2 Outages).
type Band struct {
	Start, End int64
	Kind       string // BandOutage, BandOwn, BandPortal
}

// Band kinds; each has its own CSS class and title key.
const (
	BandOutage = "outage"
	BandOwn    = "own"
	BandPortal = "portal"
)

// xSteps are the label steps of the time axis; the first that gives at most 8 labels is used.
var xSteps = [...]int64{3_600_000, 2 * 3_600_000, 3 * 3_600_000, 6 * 3_600_000, 12 * 3_600_000,
	86_400_000, 2 * 86_400_000, 7 * 86_400_000, 14 * 86_400_000, 30 * 86_400_000}

// timeAxis writes the x labels at whole steps (UTC multiples; the caller's Time puts them in the
// box's zone) and the date when the window is longer than a day.
func (o *out) timeAxis(p plot, f Format) {
	step := xSteps[len(xSteps)-1]
	for _, s := range xSteps {
		if (p.end-p.start)/s <= 8 {
			step = s
			break
		}
	}
	long := p.end-p.start > 86_400_000
	first := (p.start + step - 1) / step * step
	for t := first; t <= p.end; t += step {
		x := p.x(t)
		o.line("tick", x, bottom10, x, bottom10+40, "")
		o.label("xlabel", x, bottom10+160, "middle", f.Time(t, long))
	}
}

// valueAxis writes 5 grid lines with labels on the left (or the right) side.
func (o *out) valueAxis(p plot, f Format, unit string, right bool) {
	for i := int64(0); i <= 4; i++ {
		v := p.ymax * i / 4
		y := p.y(v)
		if !right {
			o.line("grid", left10, y, right10, y, "")
			o.label("ylabel", left10-60, y+35, "end", f.Value(v, unit))
		} else {
			o.label("ylabel", right10+60, y+35, "start", f.Value(v, unit))
		}
	}
}

// bands writes the outage, own and portal bands with their titles.
func (o *out) bands(p plot, f Format, bs []Band) {
	for _, b := range bs {
		if b.End <= p.start || b.Start >= p.end || b.End < b.Start {
			continue
		}
		x1, x2 := p.x(b.Start), p.x(b.End)
		o.rect("band-"+b.Kind, x1, top10, x2-x1, plotH10, f.Text("report.chart.band."+b.Kind)+": "+
			f.Time(b.Start, true)+" – "+f.Time(b.End, true))
	}
}

// gaps writes a gap band for each run of gap columns (no measurement: never a 0 value).
func (o *out) gaps(p plot, f Format, cols []Column) {
	for i := 0; i < len(cols); {
		if !cols[i].Gap {
			i++
			continue
		}
		j := i
		for j < len(cols) && cols[j].Gap {
			j++
		}
		class, key := "gap", "report.chart.gap"
		if cols[i].Own {
			class, key = "gap-own", "report.chart.band.own"
		}
		x1, x2 := p.x(cols[i].Start), p.x(cols[j-1].End)
		o.rect(class, x1, top10, x2-x1, plotH10, f.Text(key)+": "+f.Time(cols[i].Start, true)+" – "+f.Time(cols[j-1].End, true))
		i = j
	}
}

// pt is a point of a line series in tenths.
type pt struct{ x, y int64 }

// curve writes one sub-path per run of points (a gap ends it, R03-R02): cubic Béziers with
// Catmull-Rom tangents whose control points are clamped into the segment's y range, so a segment
// never leaves it; a lone point is a dot.
func (o *out) curve(class string, runs [][]pt, titles [][]string) {
	for r, run := range runs {
		if len(run) == 1 {
			o.mark(class+" dot", false, run[0].x, run[0].y, titles[r][0])
			continue
		}
		o.s(`<path class="`, class, `" d="M`)
		o.n(run[0].x)
		o.s(" ")
		o.n(run[0].y)
		for i := 0; i+1 < len(run); i++ {
			a, b := run[i], run[i+1]
			dx := b.x - a.x
			lo, hi := min(a.y, b.y), max(a.y, b.y)
			c1 := min(max(a.y+slope(run, i)*dx/3/scale, lo), hi)
			c2 := min(max(b.y-slope(run, i+1)*dx/3/scale, lo), hi)
			o.s(" C")
			o.n(a.x + dx/3)
			o.s(" ")
			o.n(c1)
			o.s(" ")
			o.n(b.x - dx/3)
			o.s(" ")
			o.n(c2)
			o.s(" ")
			o.n(b.x)
			o.s(" ")
			o.n(b.y)
		}
		o.s(`"/>`)
		for i, q := range run { // the touch dots: each point's time and value
			o.mark(class+" pt", false, q.x, q.y, titles[r][i])
		}
	}
}

// scale keeps the slope's fraction: slope is dy/dx x scale.
const scale = 1024

// slope is the Catmull-Rom tangent at i (one-sided at the ends), dy/dx x scale; the divisor is a
// difference of strictly growing x, never 0.
func slope(run []pt, i int) int64 {
	a, b := max(i-1, 0), min(i+1, len(run)-1)
	if run[b].x == run[a].x {
		return 0
	}
	return (run[b].y - run[a].y) * scale / (run[b].x - run[a].x)
}
