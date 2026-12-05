//go:build !router

// Package report is the web area of the SLA dossier (brief R-03 6.1, part R-03b): the dossier of
// a window as one HTML document and the window's CSV files (R-02), for the owner only. A render
// is made in full before anything is sent (4.16), one at a time (6.5).
package report

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"nmb/internal/clock"
	"nmb/internal/report/dossier"
	"nmb/internal/report/sign"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteDossier = "report.dossier"
	RouteCSV     = "report.csv"
	// RouteSpeedLog is the detailed speed test log (package EXPORTS): one signed HTML file.
	RouteSpeedLog = "report.speedlog"
	pathSpeedLog  = "/api/report/speedlog"
	pathDossier   = "/api/report/dossier"
	pathCSV       = "/api/report/csv/{kind}"
)

// CSV kinds.
const (
	KindPing    = "ping"
	KindSpeed   = "speed"
	KindOutages = "outages"
	// KindSpeedDetailed is every stored column of the speed tests and the engines' raw answers
	// flattened (package EXPORTS); KindEvents the box's event log.
	KindSpeedDetailed = "speed_detailed"
	KindEvents        = "events"
)

// MaxWebWindow bounds a window on the web route: a longer dossier cannot be held in memory before
// it is sent (brief B12, no spool yet); nmb-report's file output is the way for longer ones.
const MaxWebWindow = 31 * 24 * time.Hour

// busyWait is how long a second render waits for the first (6.5).
const busyWait = 10 * time.Second

// window is the grammar of 4.15: 1..9999 hours or days.
var window = regexp.MustCompile(`^[1-9][0-9]{0,3}[hd]$`)

// ParseWindow reads a window ("24h", "7d") and checks its bounds (1 h .. max).
func ParseWindow(s string, maxLen time.Duration) (time.Duration, bool) {
	if !window.MatchString(s) {
		return 0, false
	}
	n, _ := strconv.Atoi(s[:len(s)-1])
	d := time.Duration(n) * time.Hour
	if s[len(s)-1] == 'd' {
		d *= 24
	}
	return d, d >= time.Hour && d <= maxLen
}

// Deps are everything the area uses.
type Deps struct {
	Clock     clock.Clock
	Catalogue dossier.Catalogue
	// Load reads the window's rows and the box's facts from the store (read-only).
	Load func(ctx context.Context, start, end int64) (*dossier.Data, error)
	// CSV writes one kind's CSV of the window (R-02's writers over the store).
	CSV func(ctx context.Context, kind string, start, end int64, out *bytes.Buffer) error
	// Signer is the box's export key (brief 4.13, B4); nil, or an error, sends the files unsigned.
	Signer func() (*sign.Signer, error)
}

// Area is the report area.
type Area struct {
	d    Deps
	busy chan struct{}
}

// New checks the dependencies.
func New(d Deps) (*Area, error) {
	if d.Clock == nil || d.Catalogue == nil || d.Load == nil || d.CSV == nil {
		return nil, errors.New("web/api/report: missing dependency")
	}
	return &Area{d: d, busy: make(chan struct{}, 1)}, nil
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Register adds the owner's routes and the public results' routes.
func (a *Area) Register(r Registrar) error {
	win := server.Field{Name: "window", Kind: server.KindStr, Min: 2, Max: 5, Check: window.MatchString}
	dl := server.Field{Name: "download", Kind: server.KindStr, Min: 1, Max: 1, Check: func(s string) bool { return s == "1" }}
	if err := registerAll(r, []server.Route{
		{ID: RouteDossier, Method: http.MethodGet, Pattern: pathDossier, Role: server.RoleOwner, Rate: server.RateAction,
			Lang: true, Query: []server.Field{win}, Handler: a.serveDossier},
		{ID: RouteCSV, Method: http.MethodGet, Pattern: pathCSV, Role: server.RoleOwner, Rate: server.RateAction,
			Query: []server.Field{win}, Handler: a.serveCSV},
		{ID: RouteSpeedLog, Method: http.MethodGet, Pattern: pathSpeedLog, Role: server.RoleOwner, Rate: server.RateAction,
			Lang: true, Query: []server.Field{win, dl}, Handler: a.serveSpeedLog},
	}); err != nil {
		return err
	}
	return a.registerPublic(r)
}

// registerAll adds routes.
func registerAll(r Registrar, routes []server.Route) error {
	for _, rt := range routes {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func refuse(code, field, detail string) server.Answer {
	e := &server.Error{Code: code, Detail: detail}
	if field != "" {
		e.Issues = []server.Issue{{Field: field, Code: code}}
		e.Params = map[string]any{"field": field}
	}
	return server.Answer{Err: e}
}

// span is the request's window ending now (default 24 h).
func (a *Area) span(r *server.Request) (int64, int64, *server.Answer) {
	w := "24h"
	if r.Query.Has("window") {
		w = r.Query.Str("window")
	}
	d, ok := ParseWindow(w, MaxWebWindow)
	if !ok {
		ans := refuse(server.CodeRange, "window", "the window is 1 h to 31 d")
		return 0, 0, &ans
	}
	end := a.d.Clock.Wall().UnixMilli()
	return end - d.Milliseconds(), end, nil
}

// enter takes the one render slot, waiting at most busyWait.
func (a *Area) enter(ctx context.Context) bool {
	t := a.d.Clock.NewTimer(busyWait)
	defer t.Stop()
	select {
	case a.busy <- struct{}{}:
		return true
	case <-t.C():
	case <-ctx.Done():
	}
	return false
}

func (a *Area) leave() { <-a.busy }

func (a *Area) serveDossier(r *server.Request) server.Answer {
	if !r.Query.Has("lang") || !dossier.Known(r.Query.Str("lang")) {
		return refuse(server.CodeMissingField, "lang", "the report's language is required")
	}
	start, end, bad := a.span(r)
	if bad != nil {
		return *bad
	}
	q := "?window=" + r.Query.Str("window")
	if !r.Query.Has("window") {
		q = "?window=24h"
	}
	return a.dossier(r.Ctx, r.Query.Str("lang"), start, end, csvLinks(pathCSVBase, q))
}

// dossier renders the window's dossier in lang with links to its CSV files, signed when a key
// is there.
func (a *Area) dossier(ctx context.Context, lang string, start, end int64, links dossier.CSVLinks) server.Answer {
	if !a.enter(ctx) {
		return refuse(server.CodeOverloaded, "", "another report is being made")
	}
	defer a.leave()
	d, err := a.d.Load(ctx, start, end)
	if err != nil {
		return refuse(server.CodeUnavailable, "", "the stored measurements cannot be read")
	}
	d.CSV = links
	s := a.signer()
	if s != nil {
		d.KeyFingerprint = s.Fingerprint()
	}
	b, err := dossier.Render(ctx, a.d.Catalogue, lang, d)
	if err != nil {
		return refuse(server.CodeInternal, "", "the report could not be made")
	}
	if s != nil {
		b = s.Seal(b, sign.HTML)
	}
	return server.Answer{Body: server.Document{Type: server.DocHTML, Inline: true, Bytes: b,
		FileName: FileName(d.BoxID, start, end, lang)}}
}

func (a *Area) serveCSV(r *server.Request) server.Answer {
	kind := r.Path["kind"]
	if !slices.Contains([]string{KindPing, KindSpeed, KindOutages, KindSpeedDetailed, KindEvents}, kind) {
		return refuse(server.CodeNotFound, "", "no such file")
	}
	start, end, bad := a.span(r)
	if bad != nil {
		return *bad
	}
	return a.csv(r.Ctx, kind, start, end)
}

// csv is one kind's CSV file of the window, signed when a key is there.
func (a *Area) csv(ctx context.Context, kind string, start, end int64) server.Answer {
	if !a.enter(ctx) {
		return refuse(server.CodeOverloaded, "", "another report is being made")
	}
	defer a.leave()
	var b bytes.Buffer
	if err := a.d.CSV(ctx, kind, start, end, &b); err != nil {
		return refuse(server.CodeUnavailable, "", "the stored measurements cannot be read")
	}
	out := b.Bytes()
	if s := a.signer(); s != nil {
		out = s.Seal(out, sign.CSV)
	}
	return server.Answer{Body: server.Document{Type: server.DocCSV, Bytes: out,
		FileName: "nmb-" + kind + "_" + stamp(start) + "_" + stamp(end) + ".csv"}}
}

// csvLinks are the window's data files under base (q: "?window=...").
func csvLinks(base, q string) dossier.CSVLinks {
	return dossier.CSVLinks{Ping: base + KindPing + q, Speed: base + KindSpeed + q, Outages: base + KindOutages + q,
		SpeedDetailed: base + KindSpeedDetailed + q, Events: base + KindEvents + q}
}

const pathCSVBase = "/api/report/csv/"

// serveSpeedLog is the detailed speed test log of the window in ?lang, signed like the dossier;
// ?download=1 sends it as an attachment.
func (a *Area) serveSpeedLog(r *server.Request) server.Answer {
	w := "24h"
	if r.Query.Has("window") {
		w = r.Query.Str("window")
	}
	lang := ""
	if r.Query.Has("lang") {
		lang = r.Query.Str("lang")
	}
	return a.speedLog(r.Ctx, w, lang, r.Query.Has("download"))
}

// speedLog makes the log of the window w ending now in lang.
func (a *Area) speedLog(ctx context.Context, w, lang string, download bool) server.Answer {
	if !dossier.Known(lang) {
		return refuse(server.CodeMissingField, "lang", "the log's language is required")
	}
	dur, ok := ParseWindow(w, MaxWebWindow)
	if !ok {
		return refuse(server.CodeRange, "window", "the window is 1 h to 31 d")
	}
	end := a.d.Clock.Wall().UnixMilli()
	start := end - dur.Milliseconds()
	if !a.enter(ctx) {
		return refuse(server.CodeOverloaded, "", "another report is being made")
	}
	defer a.leave()
	d, err := a.d.Load(ctx, start, end)
	if err != nil {
		return refuse(server.CodeUnavailable, "", "the stored measurements cannot be read")
	}
	d.CSV = csvLinks(pathCSVBase, "?window="+w)
	s := a.signer()
	if s != nil {
		d.KeyFingerprint = s.Fingerprint()
	}
	b, err := dossier.RenderSpeedLog(ctx, a.d.Catalogue, lang, d)
	if err != nil {
		return refuse(server.CodeInternal, "", "the log could not be made")
	}
	if s != nil {
		b = s.Seal(b, sign.HTML)
	}
	name := strings.Replace(FileName(d.BoxID, start, end, lang), "nmb-dossier_", "nmb-speedlog_", 1)
	return server.Answer{Body: server.Document{Type: server.DocHTML, Inline: !download, Bytes: b, FileName: name}}
}

// signer is the export key, nil when there is none (the file then says it is not signed).
func (a *Area) signer() *sign.Signer {
	if a.d.Signer == nil {
		return nil
	}
	s, err := a.d.Signer()
	if err != nil {
		return nil
	}
	return s
}

// FileName is nmb-dossier_<box>_<from>_<to>_<lang>.html (brief 4.13); a box id outside
// [A-Za-z0-9._-] is left out.
func FileName(box string, start, end int64, lang string) string {
	name := "nmb-dossier_"
	if regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`).MatchString(box) {
		name += box + "_"
	}
	return name + stamp(start) + "_" + stamp(end) + "_" + lang + ".html"
}

func stamp(ms int64) string { return time.UnixMilli(ms).UTC().Format("20060102T1504Z") }
