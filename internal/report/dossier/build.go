package dossier

import (
	"bytes"
	"errors"
	"html/template"
	"strconv"
	"strings"
	"time"

	"nmb/internal/ownaction/spans"
	"nmb/internal/report/chart"
	"nmb/internal/report/figures"
	"nmb/internal/report/figures/dec"
	"nmb/internal/report/statuscode"
)

// Errors of a render (brief 4.16).
var (
	ErrLang   = errors.New("dossier: unknown language")
	ErrWindow = errors.New("dossier: the window is outside 1 h .. 120 d")
)

// renderer is one language's words and number forms.
type renderer struct {
	c    Catalogue
	lang string
	zone *time.Location
}

func (r renderer) t(key string, args ...string) string { return r.c.text(r.lang, key, args...) }

func (r renderer) dec(s string) string {
	if decimalComma[r.lang] {
		return strings.Replace(s, ".", ",", 1)
	}
	return s
}

func (r renderer) fixed(o figures.Opt[dec.Fixed], unit string) string {
	if !o.OK {
		return "–"
	}
	if unit == "" {
		return r.dec(o.V.String())
	}
	return r.dec(o.V.String()) + " " + unit
}

// scaled is v / div with places decimals (rounded half up) and unit; v >= 0.
func (r renderer) scaled(v, div int64, places int, unit string) string {
	p := int64(1)
	for range places {
		p *= 10
	}
	q := (v*p + div/2) / div
	s := strconv.FormatInt(q/p, 10)
	if places > 0 {
		frac := strconv.FormatInt(q%p+p, 10)[1:]
		s += "." + frac
	}
	s = r.dec(s)
	if unit != "" {
		s += " " + unit
	}
	return s
}

func (r renderer) us(p *int64) string {
	if p == nil {
		return "–"
	}
	return r.scaled(*p, 1000, 2, "ms")
}

func (r renderer) mbps(p *int64) string {
	if p == nil {
		return "–"
	}
	return r.scaled(*p, 1_000_000, 2, "Mbit/s")
}

func (r renderer) time(ms int64) string {
	return time.UnixMilli(ms).In(r.zone).Format("2006-01-02 15:04 -07:00")
}

func (r renderer) duration(ms int64) string {
	d := time.Duration(max(ms, 0)) * time.Millisecond
	h, m, s := int64(d/time.Hour), int64(d%time.Hour/time.Minute), int64(d%time.Minute/time.Second)
	if h > 0 {
		return strconv.FormatInt(h, 10) + " h " + strconv.FormatInt(m, 10) + " min"
	}
	if m > 0 {
		return strconv.FormatInt(m, 10) + " min " + strconv.FormatInt(s, 10) + " s"
	}
	return strconv.FormatInt(s, 10) + " s"
}

// format is the charts' words and numbers in the dossier's language and zone.
func (r renderer) format() chart.Format {
	return chart.Format{
		Text: func(k string) string { return r.t(k) },
		Value: func(v int64, unit string) string {
			switch unit {
			case chart.UnitMbps:
				return r.scaled(v, 1_000_000, 0, "Mbit/s")
			case chart.UnitPct:
				return r.scaled(v, 10, 0, "%")
			default:
				return r.scaled(v, 1000, 1, "ms")
			}
		},
		Time: func(ms int64, long bool) string {
			t := time.UnixMilli(ms).In(r.zone)
			if long {
				return t.Format("01-02 15:04")
			}
			return t.Format("15:04")
		},
	}
}

// inputs are R-01's inputs from the data.
func inputs(d *Data) figures.Inputs {
	in := figures.Inputs{Window: figures.Window{Start: d.Start, End: d.End},
		Settings: figures.Settings{Contract: d.Contract, ISPName: d.Provider}, Outages: d.Outages, Speed: d.Speed,
		IsLocal: d.IsLocal}
	for _, t := range d.Targets {
		in.Targets = append(in.Targets, figures.Target{ID: t.ID, Gateway: t.Gateway, Enabled: true})
	}
	in.Minutes = make([]figures.Minute, 0, len(d.Minutes))
	for _, m := range d.Minutes {
		if m.TargetID == nil {
			continue
		}
		in.Minutes = append(in.Minutes, figures.Minute{Target: *m.TargetID, TS: m.TS, Sent: m.Sent, Lost: m.Lost,
			RTTMin: fo(m.RTTMin), RTTAvg: fo(m.RTTAvg), RTTMax: fo(m.RTTMax), Jitter: fo(m.Jitter)})
	}
	return in
}

func fo(p *int64) figures.Opt[int64] {
	if p == nil {
		return figures.Opt[int64]{}
	}
	return figures.Opt[int64]{V: *p, OK: true}
}

// charts draws the five charts in the dossier's language.
func charts(r renderer, d *Data, in figures.Inputs, rep *figures.Report) ([]template.HTML, error) {
	w := figures.Window{Start: d.Start, End: d.End}
	cols := chart.Columns(w, in.Targets, in.Minutes, spans.Spans(nil))
	var bands []chart.Band
	for _, o := range rep.Outages {
		end := d.End
		if o.EndTS.OK {
			end = o.EndTS.V
		}
		bands = append(bands, chart.Band{Start: o.StartTS, End: end, Kind: chart.BandOutage})
	}
	for _, o := range rep.OwnOutages {
		end := d.End
		if o.EndTS.OK {
			end = o.EndTS.V
		}
		bands = append(bands, chart.Band{Start: o.StartTS, End: end, Kind: chart.BandOwn})
	}
	var pts []chart.SpeedPoint
	var shares []chart.SharePoint
	byID := map[int64]int{}
	for i := range d.Speed {
		byID[d.Speed[i].ID] = i
	}
	for _, t := range rep.Tests {
		i, ok := byID[t.ID]
		if !ok || t.Scope == statuscode.ScopeLAN || t.Status != "ok" {
			continue
		}
		row := &d.Speed[i]
		pts = append(pts, chart.SpeedPoint{TS: t.TS, Down: co(row.DownBps), Up: co(row.UpBps), Ping: co(row.PingUs)})
		for _, dir := range []struct {
			up    bool
			share figures.Shares
			d     statuscode.Direction
		}{{false, t.DownShare, statuscode.Down}, {true, t.UpShare, statuscode.Up}} {
			if !dir.share.OfOffered.OK {
				continue
			}
			pm := permille(dir.share.OfOffered.V)
			j := chart.NotJudged
			if !t.Class.NotJudged && (t.Class.Code == statuscode.Valid || t.Class.Code == statuscode.BelowSpeed) {
				j = chart.Met
				for _, bad := range t.Class.Directions {
					if bad == dir.d {
						j = chart.NotMet
					}
				}
			}
			shares = append(shares, chart.SharePoint{TS: t.TS, Up: dir.up, SharePm: pm, Judgement: j})
		}
	}
	required := int64(800)
	if c := d.Contract; c.OfferedDown > 0 && c.GuaranteedDown > 0 {
		required = c.GuaranteedDown * 1000 / c.OfferedDown
	}
	f := r.format()
	ct := chart.Contract{OfferedDown: d.Contract.OfferedDown, OfferedUp: d.Contract.OfferedUp,
		GuaranteedDown: d.Contract.GuaranteedDown, GuaranteedUp: d.Contract.GuaranteedUp}
	draws := []func(*bytes.Buffer) error{
		func(b *bytes.Buffer) error { return chart.Speed(b, w, f, pts, ct, bands) },
		func(b *bytes.Buffer) error { return chart.Compliance(b, w, f, shares, required, bands) },
		func(b *bytes.Buffer) error { return chart.Latency(b, w, f, cols, bands) },
		func(b *bytes.Buffer) error { return chart.Loss(b, w, f, cols, bands) },
		func(b *bytes.Buffer) error { return chart.Jitter(b, w, f, cols, bands) },
	}
	out := make([]template.HTML, 0, len(draws))
	for _, draw := range draws {
		var b bytes.Buffer
		if err := draw(&b); err != nil {
			return nil, err
		}
		// #nosec G203 -- the chart package escapes every text it writes (html.EscapeString) and
		// writes numbers and fixed class names only; TestChartsEscaped checks it.
		out = append(out, template.HTML(b.String()))
	}
	return out, nil
}

func co(p *int64) chart.Opt {
	if p == nil || *p < 0 {
		return chart.Opt{}
	}
	return chart.Opt{V: *p, OK: true}
}

// permille is a percent with decimals as permille (rounded down).
func permille(f dec.Fixed) int64 {
	p := uint64(1)
	for range f.Places {
		p *= 10
	}
	v := f.Units * 10 / p
	if v > 1<<40 {
		return 1 << 40
	}
	return int64(v) // #nosec G115 -- bounded above
}

// causeText is an outage cause in words; an unknown code is shown escaped as stored.
func (r renderer) causeText(code string) string {
	if t := r.t("report.cause." + code); t != "report.cause."+code {
		return t
	}
	return code
}

// Outages are R-01's outages of the data's window, the box's own ones included (Own set), each
// with its counted and own time: the rows of the outage CSV (R-02, package B11 round).
func Outages(d *Data) []figures.Outage {
	rep := figures.Compute(inputs(d))
	return append(rep.Outages, rep.OwnOutages...)
}
