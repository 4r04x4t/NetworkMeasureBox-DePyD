//go:build !router

package pages

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"nmb/internal/collector/store"
)

// Filter values (brief 5.6): an engine name, a result choice, and a day range (UTC days).
const (
	maxEngine  = 32
	dayLayout  = "2006-01-02"
	resultOK   = "ok"
	resultFail = "failed"
)

// filterForm is the filter as the form shows it; every value passed its rule or is "".
type filterForm struct {
	Engine, Result, From, Until string
}

// parseFilter takes the query's filter values; a value that breaks its rule is dropped (the
// filter is then off for it), never passed on.
func parseFilter(q url.Values) filterForm {
	var f filterForm
	if e := q.Get("engine"); validEngine(e) {
		f.Engine = e
	}
	if r := q.Get("result"); r == resultOK || r == resultFail {
		f.Result = r
	}
	if _, ok := day(q.Get("from")); ok {
		f.From = q.Get("from")
	}
	if _, ok := day(q.Get("until")); ok {
		f.Until = q.Get("until")
	}
	return f
}

func validEngine(e string) bool {
	if e == "" || len(e) > maxEngine {
		return false
	}
	for i := 0; i < len(e); i++ {
		c := e[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// day reads YYYY-MM-DD as the start of that UTC day in ms.
func day(s string) (int64, bool) {
	if len(s) != len(dayLayout) {
		return 0, false
	}
	t, err := time.Parse(dayLayout, s)
	if err != nil || t.Year() < 2000 || t.Year() > 2200 {
		return 0, false
	}
	return t.UnixMilli(), true
}

// filter is the store's form: Until counts its whole day.
func (f filterForm) filter() store.SpeedFilter {
	sf := store.SpeedFilter{Engine: f.Engine}
	switch f.Result {
	case resultOK:
		sf.Failed = -1
	case resultFail:
		sf.Failed = 1
	}
	sf.From, _ = day(f.From)
	if u, ok := day(f.Until); ok {
		sf.Until = u + int64(24*time.Hour/time.Millisecond)
	}
	return sf
}

// query is the filter as a query string ("" without one), for the language links.
func (f filterForm) query() string {
	v := url.Values{}
	for k, s := range map[string]string{"engine": f.Engine, "result": f.Result, "from": f.From, "until": f.Until} {
		if s != "" {
			v.Set(k, s)
		}
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// chart is the speed rows as two SVG polylines (download, upload) over time.
type chart struct {
	Down, Up string // "x,y x,y ..." in the 600 x 160 box
	Top      string // the figure at the top line
	Empty    bool
}

const (
	chartW = 600.0
	chartH = 160.0
)

type point struct{ t, down, up float64 }

// chartOf places the rows that have a time; a value that was not measured leaves no point.
func chartOf(rows []store.SpeedRow) chart {
	pts, t0, t1, top := chartPoints(rows)
	if len(pts) == 0 {
		return chart{Empty: true}
	}
	span := max(t1-t0, 1)
	scale := max(top, 1)
	var down, up strings.Builder
	for i := len(pts) - 1; i >= 0; i-- { // the rows come newest first
		p := pts[i]
		x := (p.t - t0) / span * chartW
		addPoint(&down, x, p.down, scale)
		addPoint(&up, x, p.up, scale)
	}
	return chart{Down: down.String(), Up: up.String(), Top: strconv.FormatFloat(scale/1e6, 'f', 0, 64)}
}

func chartPoints(rows []store.SpeedRow) ([]point, float64, float64, float64) {
	var pts []point
	t0, t1, top := 0.0, 0.0, 0.0
	for _, r := range rows {
		if r.TS.Null || !r.TS.Int {
			continue
		}
		p := point{t: r.TS.Num, down: valueOr(r.Down), up: valueOr(r.Up)}
		if len(pts) == 0 || p.t < t0 {
			t0 = p.t
		}
		t1 = max(t1, p.t)
		top = max(top, p.down, p.up)
		pts = append(pts, p)
	}
	return pts, t0, t1, top
}

func valueOr(c store.Cell) float64 {
	if c.Null || c.Num < 0 {
		return -1
	}
	return c.Num
}

func addPoint(b *strings.Builder, x, v, scale float64) {
	if v < 0 {
		return
	}
	if b.Len() > 0 {
		b.WriteByte(' ')
	}
	y := chartH - v/scale*chartH
	b.WriteString(strconv.FormatFloat(x, 'f', 1, 64) + "," + strconv.FormatFloat(y, 'f', 1, 64))
}
