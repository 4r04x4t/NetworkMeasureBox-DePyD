package dossier

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"html/template"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"nmb/internal/speedstore"
)

// The detailed speed test log (package EXPORTS; Python's generated speed test page): one
// self-contained HTML file like the dossier (no script, no outside resource, charts as inline
// SVG, every value escaped by html/template), signed by the caller with the dossier's key. It
// lists every test of the window, newest first, with every stored column and the engine's raw
// answer in a details/summary section each, and a summary table per engine.

//go:embed speedlog.html.tmpl
var speedLogText string

var speedLogPage = template.Must(template.New("speedlog").Parse(strings.Replace(speedLogText, `{{template "css"}}`, cssText, 1)))

// The log's bounds.
const (
	maxLogTests = 5000 // tests listed (the newest)
	maxLogChart = 400  // tests in the chart (the newest)
	maxRawShown = 400  // raw members shown per test
	maxCellText = 300  // characters of one shown value
)

type logTest struct {
	Summary string
	Class   string
	Fields  []kpi
	Raw     []kpi
	RawCut  string
}

type speedLogView struct {
	Lang, Title, Subtitle           string
	Facts                           []kpi
	ChartTitle                      string
	Chart                           template.HTML
	EnginesTitle                    string
	Engines                         table
	TestsTitle, TestsNone, TestsCut string
	Tests                           []logTest
	FieldsTitle, RawTitle, RawNone  string
	DownloadsTitle                  string
	Downloads                       []link
	Footer, Unsigned                string
}

// RenderSpeedLog makes the speed test log of d (d.Speed, any order) in lang.
func RenderSpeedLog(ctx context.Context, c Catalogue, lang string, d *Data) ([]byte, error) {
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
	rows := slices.Clone(d.Speed)
	sort.SliceStable(rows, func(i, j int) bool {
		return rows[i].TS > rows[j].TS || rows[i].TS == rows[j].TS && rows[i].ID > rows[j].ID
	})
	v := speedLogView{Lang: htmlLang(lang), Title: r.t("speedlog.title"), Subtitle: r.t("speedlog.subtitle"),
		ChartTitle: r.t("speedlog.chart.title"), EnginesTitle: r.t("speedlog.engines.title"), TestsTitle: r.t("speedlog.tests.title"),
		FieldsTitle: r.t("speedlog.fields"), RawTitle: r.t("speedlog.raw"), RawNone: r.t("speedlog.raw_none")}
	v.Facts = []kpi{{r.t("report.header.box"), orUnknown(r, d.BoxID)},
		{r.t("speedlog.period"), r.time(d.Start) + " – " + r.time(d.End)},
		{r.t("speedlog.count"), strconv.Itoa(len(rows))}}
	v.Chart = speedChart(r, rows)
	v.Engines = engineTable(r, rows)
	if len(rows) == 0 {
		v.TestsNone = r.t("speedlog.tests.none")
	}
	if len(rows) > maxLogTests {
		v.TestsCut = r.t("speedlog.tests.cut", "n", strconv.Itoa(maxLogTests))
		rows = rows[:maxLogTests]
	}
	tests, err := logEntries(ctx, r, rows)
	if err != nil {
		return nil, err
	}
	v.Tests = tests
	v.Downloads = speedDownloads(r, d)
	if len(v.Downloads) > 0 {
		v.DownloadsTitle = r.t("report.downloads.title")
	}
	v.Footer = r.t("speedlog.footer", "box", orUnknown(r, d.BoxID), "generated", r.time(d.Generated), "version", orUnknown(r, d.Version))
	v.Unsigned = r.t("report.unsigned")
	if d.KeyFingerprint != "" {
		v.Unsigned = r.t("report.signed", "key", d.KeyFingerprint)
	}
	var b bytes.Buffer
	if err := speedLogPage.Execute(&b, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// logEntry is one test: its summary line and every stored column that is set.
func logEntry(r renderer, x *speedstore.Row) logTest {
	t := logTest{Class: "failed"}
	if x.Status == "ok" {
		t.Class = "ok"
	}
	t.Summary = r.t("speedlog.test.summary", "time", r.time(x.TS), "engine", short(x.Engine), "status", short(x.Status),
		"down", r.mbps(x.DownBps), "up", r.mbps(x.UpBps), "ping", r.us(x.PingUs))
	v := reflect.ValueOf(x).Elem()
	typ := v.Type()
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if name == "raw_json" {
			continue
		}
		if s, ok := fieldText(r, name, v.Field(i)); ok {
			t.Fields = append(t.Fields, kpi{name, s})
		}
	}
	raw, cut := flatRaw(x.RawJSON)
	t.Raw = raw
	if cut > 0 {
		t.RawCut = r.t("speedlog.raw_cut", "n", strconv.Itoa(cut))
	}
	return t
}

// fieldText is a column's shown value with its unit; false when it is not set.
func fieldText(r renderer, name string, f reflect.Value) (string, bool) {
	if f.Kind() == reflect.Pointer {
		if f.IsNil() {
			return "", false
		}
		f = f.Elem()
	}
	switch f.Kind() {
	case reflect.String:
		if f.String() == "" {
			return "", false
		}
		return short(f.String()), true
	case reflect.Float64:
		s := r.dec(strconv.FormatFloat(f.Float(), 'f', -1, 64))
		switch {
		case strings.HasSuffix(name, "_ms"):
			s += " ms"
		case strings.HasSuffix(name, "_pct"):
			s += " %"
		}
		return s, true
	case reflect.Int64:
		return intText(r, name, f.Int()), true
	}
	return "", false
}

// intText is an integer column's shown value; the name's suffix gives the unit.
func intText(r renderer, name string, n int64) string {
	switch {
	case name == "ts" || strings.HasSuffix(name, "_ts"):
		return r.time(n)
	case strings.HasSuffix(name, "_bps"):
		return r.mbps(&n)
	case strings.HasSuffix(name, "_us"):
		return r.us(&n)
	case strings.HasSuffix(name, "_ms"):
		return strconv.FormatInt(n, 10) + " ms"
	case strings.HasSuffix(name, "_kbps"):
		return strconv.FormatInt(n, 10) + " kbit/s"
	case strings.HasPrefix(name, "bytes_"):
		return strconv.FormatInt(n, 10) + " B"
	}
	return strconv.FormatInt(n, 10)
}

// logEntries are the log's test entries; ctx is checked every 500 rows.
func logEntries(ctx context.Context, r renderer, rows []speedstore.Row) ([]logTest, error) {
	var out []logTest
	for i := range rows {
		if i%500 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		out = append(out, logEntry(r, &rows[i]))
	}
	return out, nil
}

// speedDownloads are the links to the speed CSV files; only paths of this box are linked.
func speedDownloads(r renderer, d *Data) []link {
	var out []link
	for _, l := range []struct{ key, href string }{{"speedlog.downloads.detailed", d.CSV.SpeedDetailed}, {"report.downloads.speed", d.CSV.Speed}} {
		if l.href != "" && l.href[0] == '/' {
			out = append(out, link{Text: r.t(l.key), Href: template.URL(l.href)}) // #nosec G203 -- a fixed path of this box
		}
	}
	return out
}

// flatRaw is the raw answer's members by path, at most maxRawShown, and how many more there were.
func flatRaw(raw *string) ([]kpi, int) {
	if raw == nil || *raw == "" {
		return nil, 0
	}
	if len(*raw) > 256<<10 {
		return nil, 1
	}
	dec := json.NewDecoder(strings.NewReader(*raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil, 1
	}
	var out []kpi
	cut := 0
	var walk func(path string, v any, depth int)
	walk = func(path string, v any, depth int) {
		if depth > 8 {
			cut++
			return
		}
		switch x := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				walk(joinPath(path, k), x[k], depth+1)
			}
		case []any:
			for i, e := range x {
				walk(joinPath(path, strconv.Itoa(i)), e, depth+1)
			}
		default:
			if len(out) >= maxRawShown {
				cut++
				return
			}
			out = append(out, kpi{short(path), short(scalarText(x))})
		}
	}
	walk("", v, 0)
	return out, cut
}

// scalarText is a JSON scalar as text; null and other values are empty.
func scalarText(v any) string {
	switch y := v.(type) {
	case json.Number:
		return y.String()
	case bool:
		return strconv.FormatBool(y)
	case string:
		return y
	}
	return ""
}

func joinPath(path, k string) string {
	if path == "" {
		return k
	}
	return path + "." + k
}

// short cuts a shown text to maxCellText characters.
func short(s string) string {
	if n := 0; len(s) > maxCellText {
		for i := range s {
			if n == maxCellText {
				return s[:i] + "…"
			}
			n++
		}
	}
	return s
}

// engineTable is one row per engine: tests, successful ones, median and best down and up,
// median ping (successful tests only).
func engineTable(r renderer, rows []speedstore.Row) table {
	t := table{Head: []string{r.t("speedlog.engines.engine"), r.t("speedlog.engines.tests"), r.t("speedlog.engines.ok"),
		r.t("speedlog.engines.down_median"), r.t("speedlog.engines.down_max"), r.t("speedlog.engines.up_median"),
		r.t("speedlog.engines.up_max"), r.t("speedlog.engines.ping_median")}}
	type agg struct {
		n, ok          int
		down, up, ping []int64
	}
	by := map[string]*agg{}
	var names []string
	for i := range rows {
		x := &rows[i]
		a := by[x.Engine]
		if a == nil {
			a = &agg{}
			by[x.Engine] = a
			names = append(names, x.Engine)
		}
		a.n++
		if x.Status != "ok" {
			continue
		}
		a.ok++
		for _, p := range []struct {
			v   *int64
			dst *[]int64
		}{{x.DownBps, &a.down}, {x.UpBps, &a.up}, {x.PingUs, &a.ping}} {
			if p.v != nil {
				*p.dst = append(*p.dst, *p.v)
			}
		}
	}
	sort.Strings(names)
	for _, name := range names {
		a := by[name]
		t.Rows = append(t.Rows, []cell{{Text: short(name)}, {Text: strconv.Itoa(a.n)}, {Text: strconv.Itoa(a.ok)},
			{Text: r.mbps(median(a.down))}, {Text: r.mbps(maxOf(a.down))}, {Text: r.mbps(median(a.up))}, {Text: r.mbps(maxOf(a.up))},
			{Text: r.us(median(a.ping))}})
	}
	return t
}

func median(v []int64) *int64 {
	if len(v) == 0 {
		return nil
	}
	s := slices.Clone(v)
	slices.Sort(s)
	m := s[len(s)/2]
	if len(s)%2 == 0 {
		m = (s[len(s)/2-1] + s[len(s)/2]) / 2
	}
	return &m
}

func maxOf(v []int64) *int64 {
	if len(v) == 0 {
		return nil
	}
	m := slices.Max(v)
	return &m
}

// speedChart is the down and up speeds of the newest maxLogChart tests, oldest left, as bars.
func speedChart(r renderer, rows []speedstore.Row) template.HTML {
	n := min(len(rows), maxLogChart)
	if n == 0 {
		return ""
	}
	var top int64 = 1
	for i := range n {
		for _, p := range []*int64{rows[i].DownBps, rows[i].UpBps} {
			if p != nil && *p > top {
				top = *p
			}
		}
	}
	const w, h, left, bottom = 1000, 240, 70, 20
	slot := float64(w-left) / float64(n)
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 1000 260" role="img" xmlns="http://www.w3.org/2000/svg">`)
	b.WriteString(`<rect class="frame" x="70" y="0" width="930" height="240"/>`)
	for _, f := range []int64{0, 2, 4} { // the axis: 0, half, top
		y := h - float64(h)*float64(f)/4
		v := top * f / 4
		b.WriteString(`<line class="grid" x1="70" x2="1000" y1="` + num(y) + `" y2="` + num(y) + `"/>`)
		b.WriteString(`<text class="ylabel" x="66" y="` + num(y+4) + `" text-anchor="end">` + template.HTMLEscapeString(r.mbps(&v)) + `</text>`)
	}
	for i := range n {
		x := &rows[n-1-i] // oldest left
		x0 := float64(left) + float64(i)*slot
		bar := func(p *int64, off float64, cls string) {
			if p == nil || *p <= 0 {
				return
			}
			bh := float64(h) * float64(*p) / float64(top)
			b.WriteString(`<rect class="` + cls + `" x="` + num(x0+off) + `" y="` + num(float64(h)-bh) + `" width="` + num(max(slot/2-0.5, 0.5)) +
				`" height="` + num(bh) + `"><title>` + template.HTMLEscapeString(r.time(x.TS)+" "+x.Engine+" "+r.mbps(p)) + `</title></rect>`)
		}
		bar(x.DownBps, 0, "down")
		bar(x.UpBps, slot/2, "up")
	}
	b.WriteString(`<text class="xlabel" x="70" y="` + strconv.Itoa(h+bottom-4) + `">` + template.HTMLEscapeString(r.time(rows[n-1].TS)) + `</text>`)
	b.WriteString(`<text class="xlabel" x="1000" y="` + strconv.Itoa(h+bottom-4) + `" text-anchor="end">` + template.HTMLEscapeString(r.time(rows[0].TS)) + `</text>`)
	b.WriteString(`<rect class="down" x="80" y="6" width="10" height="10"/><text class="xlabel" x="94" y="15">` + template.HTMLEscapeString(r.t("speedlog.chart.down")) + `</text>`)
	b.WriteString(`<rect class="up" x="200" y="6" width="10" height="10"/><text class="xlabel" x="214" y="15">` + template.HTMLEscapeString(r.t("speedlog.chart.up")) + `</text>`)
	b.WriteString(`</svg>`)
	return template.HTML(b.String()) // #nosec G203 -- built here; every text is escaped above
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) }
