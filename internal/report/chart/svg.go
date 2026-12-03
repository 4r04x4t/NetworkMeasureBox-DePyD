package chart

import (
	"bufio"
	"html"
	"io"
	"strconv"
)

// Geometry (4.7.1), in tenths of a unit: viewBox 0 0 800 380, plot x 64..736, y 24..324.
const (
	viewW, viewH = 800, 380
	left10       = 640
	plotW10      = 6720
	top10        = 240
	plotH10      = 3000
	right10      = left10 + plotW10
	bottom10     = top10 + plotH10
)

// Units of a value axis; the floor of each axis's top (4.7.1).
const (
	UnitMs   = "ms"     // values in µs
	UnitMbps = "mbit_s" // values in bit/s
	UnitPct  = "pct"    // values in permille
)

func floorOf(unit string) int64 {
	switch unit {
	case UnitMbps:
		return 1_000_000
	case UnitPct:
		return 10
	default:
		return 1000
	}
}

// Format renders the words and numbers of a chart in the dossier's language and zone.
type Format struct {
	// Text is the text of a key (report.chart.*).
	Text func(key string) string
	// Value is v (µs, bit/s or permille, by unit) as a label with its unit.
	Value func(v int64, unit string) string
	// Time is a wall time (ms) as an axis label; long: the date is part of it.
	Time func(ms int64, long bool) string
}

// nice is the next of 1, 2, 2.5, 5 x 10^k at or above v (at least floor).
func nice(v, floor int64) int64 {
	v = max(v, floor)
	for p := int64(1); p > 0 && p <= 1<<58; p *= 10 {
		for _, m := range [...]int64{10, 20, 25, 50} {
			if c := m * p; c%10 == 0 && c/10 >= v {
				return c / 10
			}
		}
	}
	return v
}

// tenths writes a coordinate in tenths with one decimal.
func tenths(b []byte, v int64) []byte {
	if v < 0 {
		b = append(b, '-')
		v = -v
	}
	b = strconv.AppendInt(b, v/10, 10)
	return append(append(b, '.'), byte('0'+v%10))
}

// plot is one chart's projection.
type plot struct {
	start, end int64
	ymax       int64
}

func (p plot) x(t int64) int64 {
	t = min(max(t, p.start), p.end)
	return left10 + (t-p.start)*plotW10/(p.end-p.start)
}

func (p plot) y(v int64) int64 {
	v = min(max(v, 0), p.ymax)
	return top10 + plotH10 - v*plotH10/p.ymax
}

// out is the SVG writer: errors are kept and returned once.
type out struct {
	w   *bufio.Writer
	buf []byte
}

func newOut(w io.Writer) *out { return &out{w: bufio.NewWriter(w)} }

func (o *out) s(parts ...string) {
	for _, p := range parts {
		_, _ = o.w.WriteString(p)
	}
}

func (o *out) n(v int64) {
	o.buf = tenths(o.buf[:0], v)
	_, _ = o.w.Write(o.buf)
}

// t writes text escaped for XML.
func (o *out) t(s string) { o.s(html.EscapeString(s)) }

func (o *out) done() error { return o.w.Flush() }

// open writes the svg element with its title and description (accessibility, 4.7).
func (o *out) open(class, title, desc string) {
	o.s(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 `, strconv.Itoa(viewW), " ", strconv.Itoa(viewH),
		`" role="img" class="chart `, class, `"><title>`)
	o.t(title)
	o.s(`</title><desc>`)
	o.t(desc)
	o.s(`</desc><rect class="frame" x="`)
	o.n(left10)
	o.s(`" y="`)
	o.n(top10)
	o.s(`" width="`)
	o.n(plotW10)
	o.s(`" height="`)
	o.n(plotH10)
	o.s(`"/>`)
}

func (o *out) close() { o.s(`</svg>`) }

// empty is the frame with the chart's "no measurement" text (4.7 Empty chart).
func (o *out) empty(f Format, key string) {
	o.s(`<text class="empty" x="400.0" y="174.0" text-anchor="middle">`)
	o.t(f.Text(key))
	o.s(`</text>`)
}

// rect writes a rectangle in tenths with a class and a title.
func (o *out) rect(class string, x, y, w, h int64, title string) {
	o.s(`<rect class="`, class, `" x="`)
	o.n(x)
	o.s(`" y="`)
	o.n(y)
	o.s(`" width="`)
	o.n(max(w, 1))
	o.s(`" height="`)
	o.n(max(h, 0))
	if title == "" {
		o.s(`"/>`)
		return
	}
	o.s(`"><title>`)
	o.t(title)
	o.s(`</title></rect>`)
}

func (o *out) line(class string, x1, y1, x2, y2 int64, title string) {
	o.s(`<line class="`, class, `" x1="`)
	o.n(x1)
	o.s(`" y1="`)
	o.n(y1)
	o.s(`" x2="`)
	o.n(x2)
	o.s(`" y2="`)
	o.n(y2)
	if title == "" {
		o.s(`"/>`)
		return
	}
	o.s(`"><title>`)
	o.t(title)
	o.s(`</title></line>`)
}

// mark is a point: a circle, or a square for the second shape (series differ by shape, 4.7).
func (o *out) mark(class string, square bool, x, y int64, title string) {
	if square {
		o.s(`<rect class="`, class, `" x="`)
		o.n(x - 30)
		o.s(`" y="`)
		o.n(y - 30)
		o.s(`" width="6.0" height="6.0"><title>`)
	} else {
		o.s(`<circle class="`, class, `" cx="`)
		o.n(x)
		o.s(`" cy="`)
		o.n(y)
		o.s(`" r="3.0"><title>`)
	}
	o.t(title)
	if square {
		o.s(`</title></rect>`)
	} else {
		o.s(`</title></circle>`)
	}
}

func (o *out) label(class string, x, y int64, anchor, text string) {
	o.s(`<text class="`, class, `" x="`)
	o.n(x)
	o.s(`" y="`)
	o.n(y)
	o.s(`" text-anchor="`, anchor, `">`)
	o.t(text)
	o.s(`</text>`)
}
