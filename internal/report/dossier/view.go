package dossier

import (
	"bytes"
	"context"
	"html/template"
	"strconv"
	"strings"
	"time"

	"nmb/internal/report/figures"
	"nmb/internal/report/statuscode"
)

// cell is one table cell: text, and a class (a judgement or a mark) that is one of the fixed names.
type cell struct {
	Text  string
	Class string
}

type kpi struct{ Label, Value string }

type table struct {
	Head []string
	Rows [][]cell
}

// view is everything the template shows, every text already in the dossier's language.
type view struct {
	Lang, Title, Subtitle, Short, Full string
	Facts                              []kpi
	ContractTitle                      string
	Contract                           []kpi
	ContractNone                       string
	VerdictTitle, Verdict, VerdictNote string
	VerdictClass                       string
	Reasons                            string
	KPIs                               []kpi
	ChartsTitle                        string
	Charts                             []template.HTML
	StatsTitle                         string
	Stats                              table
	OutagesTitle, OutagesNone          string
	Outages                            table
	TestsTitle, TestsNone              string
	Tests                              table
	TargetsTitle                       string
	Targets                            table
	MinutesTitle, MinutesIntro         string
	MinutesNone, MinutesCut            string
	Minutes                            table
	MethodTitle                        string
	Method                             []string
	CompareTitle, CompareIntro         string
	CompareCountry, CompareNone        string
	Compare                            table
	DownloadsTitle                     string
	Downloads                          []link
	Footer, Unsigned                   string
}

type link struct {
	Text string
	Href template.URL
}

// Render makes the dossier of d in lang and returns its bytes (made in full before anything
// is sent: brief 4.16). It reads nothing but d.
func Render(ctx context.Context, c Catalogue, lang string, d *Data) ([]byte, error) {
	if !Known(lang) || c[lang] == nil {
		return nil, ErrLang
	}
	if d.End-d.Start < MinWindow || d.End-d.Start > MaxWindow {
		return nil, ErrWindow
	}
	zone := d.Zone
	if zone == nil {
		zone = time.UTC
	}
	r := renderer{c: c, lang: lang, zone: zone}
	in := inputs(d)
	rep := figures.Compute(in)
	v := view{Lang: htmlLang(lang), Title: r.t("report.title"), Subtitle: r.t("report.subtitle"),
		Short: r.t("report.disclaimer.short"), Full: r.t("report.disclaimer.full")}
	r.header(&v, d, &rep)
	r.contract(&v, d)
	r.verdict(&v, &rep)
	var err error
	v.ChartsTitle = r.t("report.charts.title")
	if v.Charts, err = charts(r, d, in, &rep); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.stats(&v, &rep)
	r.outages(&v, &rep)
	r.tests(&v, d, &rep)
	r.targets(&v, d, &rep)
	r.minutes(&v, d)
	v.MethodTitle = r.t("report.method.title")
	v.Method = []string{r.t("report.method.ping"), r.t("report.method.speed"), r.t("report.method.own")}
	r.downloads(&v, d)
	v.Footer = r.t("report.footer", "box", orUnknown(r, d.BoxID), "from", r.time(d.Start), "to", r.time(d.End),
		"generated", r.time(d.Generated), "version", orUnknown(r, d.Version))
	v.Unsigned = r.t("report.unsigned")
	if d.KeyFingerprint != "" {
		v.Unsigned = r.t("report.signed", "key", d.KeyFingerprint)
	}
	r.comparison(&v, d, &rep)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := page.get().Execute(&b, &v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func htmlLang(l string) string {
	if l == "pt_br" {
		return "pt-BR"
	}
	return l
}

func orUnknown(r renderer, s string) string {
	if s == "" {
		return r.t("report.unknown")
	}
	return s
}

func (r renderer) header(v *view, d *Data, rep *figures.Report) {
	v.Facts = []kpi{{r.t("report.header.box"), orUnknown(r, d.BoxID)},
		{r.t("report.header.period"), r.time(d.Start) + " – " + r.time(d.End)},
		{r.t("report.header.length"), r.duration(d.End - d.Start)}}
	if d.Provider != "" {
		v.Facts = append(v.Facts, kpi{r.t("report.header.provider"), d.Provider})
	}
	v.Facts = append(v.Facts, kpi{r.t("report.header.tests"), strconv.FormatInt(rep.Speed.Total, 10)},
		kpi{r.t("report.header.generated"), r.time(d.Generated)}, kpi{r.t("report.header.version"), orUnknown(r, d.Version)})
}

func (r renderer) contract(v *view, d *Data) {
	v.ContractTitle = r.t("report.contract.title")
	for _, c := range []struct {
		key string
		bps int64
	}{{"offered_down", d.Contract.OfferedDown}, {"guaranteed_down", d.Contract.GuaranteedDown},
		{"offered_up", d.Contract.OfferedUp}, {"guaranteed_up", d.Contract.GuaranteedUp}} {
		if c.bps > 0 {
			bps := c.bps
			v.Contract = append(v.Contract, kpi{r.t("report.contract." + c.key), r.mbps(&bps)})
		}
	}
	if len(v.Contract) == 0 {
		v.ContractNone = r.t("report.contract.none")
	}
}

func (r renderer) verdict(v *view, rep *figures.Report) {
	vd := rep.Verdict
	if !vd.Known() {
		vd = figures.Unknown
	}
	v.VerdictTitle, v.VerdictClass = r.t("report.verdict.title"), string(vd)
	v.Verdict, v.VerdictNote = r.t("report.verdict."+string(vd)), r.t("report.verdict.note")
	if len(rep.Reasons) > 0 {
		s := r.t("report.verdict.reasons") + ": "
		for i, x := range rep.Reasons {
			if i > 0 {
				s += ", "
			}
			s += r.t("report.reason." + string(x))
		}
		v.Reasons = s
	}
	downtime := "–"
	if rep.Availability.Pct.OK {
		downtime = r.duration(rep.Availability.OutageMs)
	}
	outs := "–"
	if rep.Availability.Pct.OK {
		outs = strconv.Itoa(len(rep.Outages))
	}
	v.KPIs = []kpi{{r.t("report.kpi.availability"), r.fixed(rep.Availability.Pct, "%")},
		{r.t("report.kpi.outages"), outs}, {r.t("report.kpi.downtime"), downtime},
		{r.t("report.kpi.latency"), r.fixed(rep.Ping.RTT.Mean, "ms")}, {r.t("report.kpi.loss"), r.fixed(rep.Ping.LossPct, "%")},
		{r.t("report.kpi.download"), r.fixed(rep.Speed.Down.Mean, "Mbit/s")}, {r.t("report.kpi.upload"), r.fixed(rep.Speed.Up.Mean, "Mbit/s")},
		{r.t("report.kpi.compliance"), r.fixed(rep.Speed.CompliancePct, "%")}}
}

func (r renderer) stats(v *view, rep *figures.Report) {
	v.StatsTitle = r.t("report.stats.title")
	v.Stats.Head = []string{r.t("report.stats.figure"), r.t("report.stats.mean"), r.t("report.stats.median"), r.t("report.stats.p95"),
		r.t("report.stats.min"), r.t("report.stats.max"), r.t("report.stats.stddev")}
	row := func(key string, s figures.Stats, unit string) []cell {
		return []cell{{Text: r.t(key)}, {Text: r.fixed(s.Mean, unit)}, {Text: r.fixed(s.Median, unit)}, {Text: r.fixed(s.P95, unit)},
			{Text: r.fixed(s.Min, unit)}, {Text: r.fixed(s.Max, unit)}, {Text: r.fixed(s.Stddev, unit)}}
	}
	only := func(key, val string) []cell {
		return []cell{{Text: r.t(key)}, {Text: val}, {Text: "–"}, {Text: "–"}, {Text: "–"}, {Text: "–"}, {Text: "–"}}
	}
	v.Stats.Rows = [][]cell{row("report.stats.download", rep.Speed.Down.Stats, "Mbit/s"), row("report.stats.upload", rep.Speed.Up.Stats, "Mbit/s"),
		row("report.stats.latency", rep.Ping.RTT, "ms"), only("report.stats.jitter", r.fixed(rep.Ping.Jitter, "ms")),
		only("report.stats.loss", r.fixed(rep.Ping.LossPct, "%"))}
}

func (r renderer) outages(v *view, rep *figures.Report) {
	v.OutagesTitle = r.t("report.outages.title")
	if !rep.Availability.Pct.OK && len(rep.Outages) == 0 {
		v.OutagesNone = r.t("report.outages.unmeasured")
		return
	}
	if len(rep.Outages)+len(rep.OwnOutages) == 0 {
		v.OutagesNone = r.t("report.outages.none")
		return
	}
	v.Outages.Head = []string{r.t("report.outages.start"), r.t("report.outages.end"), r.t("report.outages.duration"), r.t("report.outages.cause")}
	add := func(o figures.Outage, own bool) {
		end := cell{Text: r.t("report.outages.ongoing"), Class: "open"}
		if o.EndTS.OK {
			end = cell{Text: r.time(o.EndTS.V)}
		}
		cause := cell{Text: r.causeText(o.Cause)}
		if own {
			cause = cell{Text: r.t("report.outages.own"), Class: "own"}
		}
		v.Outages.Rows = append(v.Outages.Rows, []cell{{Text: r.time(o.StartTS)}, end, {Text: r.duration(o.CountedMs)}, cause})
	}
	for _, o := range rep.Outages {
		add(o, false)
	}
	for _, o := range rep.OwnOutages {
		add(o, true)
	}
}

func (r renderer) tests(v *view, d *Data, rep *figures.Report) {
	v.TestsTitle = r.t("report.tests.title")
	if len(d.Speed) == 0 {
		v.TestsNone = r.t("report.tests.none")
		return
	}
	byID := map[int64]*figures.Test{}
	for i := range rep.Tests {
		byID[rep.Tests[i].ID] = &rep.Tests[i]
	}
	v.Tests.Head = []string{r.t("report.tests.time"), r.t("report.tests.status"), r.t("report.tests.download"),
		r.t("report.tests.upload"), r.t("report.tests.ping"), r.t("report.tests.engine"), r.t("report.tests.server")}
	for i := len(d.Speed) - 1; i >= 0; i-- { // newest first
		row := &d.Speed[i]
		status := r.t("report.status." + row.Status)
		if status == "report.status."+row.Status {
			status = row.Status
		}
		down, up := cell{Text: r.mbps(row.DownBps)}, cell{Text: r.mbps(row.UpBps)}
		if t := byID[row.ID]; t != nil && t.Scope != statuscode.ScopeLAN {
			down = r.share(down, t.DownShare, t, statuscode.Down)
			up = r.share(up, t.UpShare, t, statuscode.Up)
		}
		server := serverCell(row.ServerName, row.ServerLocation)
		v.Tests.Rows = append(v.Tests.Rows, []cell{{Text: r.time(row.TS)}, {Text: status}, down, up, {Text: r.us(row.PingUs)},
			{Text: row.Engine}, {Text: server}})
	}
}

// share adds the share of the offered speed and the class from R-01's judgement of that
// direction (never a threshold of the dossier's own; brief 4.6).
func (r renderer) share(c cell, s figures.Shares, t *figures.Test, dir statuscode.Direction) cell {
	if !s.OfOffered.OK {
		return c
	}
	c.Text += " (" + r.fixed(s.OfOffered, "%") + " " + r.t("report.tests.share") + ")"
	c.Class = "not_judged"
	if !t.Class.NotJudged && (t.Class.Code == statuscode.Valid || t.Class.Code == statuscode.BelowSpeed) {
		c.Class = "met"
		for _, bad := range t.Class.Directions {
			if bad == dir {
				c.Class = "not_met"
			}
		}
	}
	return c
}

func (r renderer) targetName(d *Data, id int64) string {
	for _, t := range d.Targets {
		if t.ID == id {
			if t.Label != "" && t.Label != t.Addr {
				return t.Label + " (" + t.Addr + ")"
			}
			return t.Addr
		}
	}
	return "#" + strconv.FormatInt(id, 10)
}

func (r renderer) targets(v *view, d *Data, rep *figures.Report) {
	v.TargetsTitle = r.t("report.targets.title")
	v.Targets.Head = []string{r.t("report.targets.target"), r.t("report.targets.sent"), r.t("report.targets.lost"),
		r.t("report.targets.loss"), r.t("report.targets.mean"), r.t("report.targets.p95")}
	for _, t := range rep.Targets {
		name := cell{Text: r.targetName(d, t.ID)}
		if t.Gateway {
			name.Text += " — " + r.t("report.targets.gateway")
			name.Class = "own"
		}
		v.Targets.Rows = append(v.Targets.Rows, []cell{name, {Text: strconv.FormatInt(t.Sent, 10)}, {Text: strconv.FormatInt(t.Lost, 10)},
			{Text: r.fixed(t.LossPct, "%")}, {Text: r.fixed(t.AvgRTT, "ms")}, {Text: r.fixed(t.P95RTT, "ms")}})
	}
}

func (r renderer) minutes(v *view, d *Data) {
	v.MinutesTitle = r.t("report.minutes.title")
	v.MinutesIntro = r.t("report.minutes.intro", "zone", time.UnixMilli(d.Start).In(r.zone).Format("MST -07:00"))
	if len(d.Minutes) == 0 {
		v.MinutesNone = r.t("report.minutes.none")
		return
	}
	v.Minutes.Head = []string{r.t("report.minutes.minute"), r.t("report.minutes.target"), r.t("report.minutes.sent"),
		r.t("report.minutes.lost"), r.t("report.minutes.loss"), r.t("report.minutes.min"), r.t("report.minutes.mean"),
		r.t("report.minutes.p95"), r.t("report.minutes.max"), r.t("report.minutes.jitter")}
	names := map[int64]string{}
	for i, m := range d.Minutes {
		if i == MaxMinuteRows {
			v.MinutesCut = r.t("report.minutes.cut", "n", strconv.Itoa(MaxMinuteRows))
			break
		}
		name := m.Addr
		if m.TargetID != nil {
			if n, ok := names[*m.TargetID]; ok {
				name = n
			} else {
				name = r.targetName(d, *m.TargetID)
				names[*m.TargetID] = name
			}
		}
		loss := "–"
		if m.Sent > 0 && m.Lost >= 0 && m.Lost <= m.Sent {
			loss = r.scaled(m.Lost*10000/m.Sent, 100, 2, "%")
		}
		v.Minutes.Rows = append(v.Minutes.Rows, []cell{{Text: r.time(m.TS)}, {Text: name}, {Text: strconv.FormatInt(m.Sent, 10)},
			{Text: strconv.FormatInt(m.Lost, 10)}, {Text: loss}, {Text: r.us(m.RTTMin)}, {Text: r.us(m.RTTAvg)}, {Text: r.us(m.RTTP95)},
			{Text: r.us(m.RTTMax)}, {Text: r.us(m.Jitter)}})
	}
}

func (r renderer) downloads(v *view, d *Data) {
	for _, l := range []struct{ key, href string }{{"report.downloads.ping", d.CSV.Ping}, {"report.downloads.speed", d.CSV.Speed}, {"speedlog.downloads.detailed", d.CSV.SpeedDetailed},
		{"report.downloads.outages", d.CSV.Outages}, {"speedlog.downloads.events", d.CSV.Events}} {
		if l.href != "" && l.href[0] == '/' { // the box's own relative address only
			v.Downloads = append(v.Downloads, link{Text: r.t(l.key), Href: template.URL(l.href)}) // #nosec G203 -- a fixed path of this box
		}
	}
	if len(v.Downloads) > 0 {
		v.DownloadsTitle = r.t("report.downloads.title")
	}
}

// serverCell is a row's server: its name and location joined by " · " (package SRVLOC).
func serverCell(name, location *string) string {
	var parts []string
	for _, p := range []*string{name, location} {
		if p != nil && *p != "" {
			parts = append(parts, *p)
		}
	}
	return strings.Join(parts, " · ")
}
