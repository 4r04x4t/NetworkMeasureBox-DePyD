//go:build !router

package pages

import (
	"bytes"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"nmb/internal/collector/store"
)

// page is what every template gets.
type page struct {
	Lang  string
	T     func(string) string
	Langs []langLink
	Self  string // the page's path and query without lang, for the language links
	Title string
	Msg   string
	Data  any
}

type langLink struct {
	Code, Name, Href string
	On               bool
}

func newPage(l lang, self string, title key) *page {
	p := &page{Lang: l.code(), T: l.byName, Self: self, Title: l.t(title)}
	sep := "?"
	if strings.Contains(self, "?") {
		sep = "&"
	}
	for i, c := range langs {
		p.Langs = append(p.Langs, langLink{Code: c, Name: langNames[i], Href: self + sep + "lang=" + c, On: lang(i) == l})
	}
	return p
}

// render writes a page whole: a template error never leaves half a page.
func (h *Handler) render(w http.ResponseWriter, status int, name string, p *page) {
	var buf bytes.Buffer
	if err := h.tmpl.ExecuteTemplate(&buf, name, p); err != nil {
		http.Error(w, "page error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (h *Handler) message(w http.ResponseWriter, status int, l lang, k key) {
	p := newPage(l, "/", kTitle)
	p.Msg = l.t(k)
	h.render(w, status, "msg", p)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, l lang) {
	q := r.URL.Query().Get("q")
	if len(q) > maxQuery {
		q = q[:maxQuery]
	}
	rows, err := h.o.Store.Boxes(q, store.MaxBoxList)
	if err != nil {
		h.message(w, http.StatusServiceUnavailable, l, kBusy)
		return
	}
	self := "/"
	if q != "" {
		self += "?q=" + url.QueryEscape(q)
	}
	p := newPage(l, self, kTitle)
	p.Data = struct {
		Q    string
		Rows []store.BoxRow
	}{q, rows}
	h.render(w, http.StatusOK, "list", p)
}

type boxData struct {
	Box     store.BoxRow
	Form    filterForm
	Engines []string
	Rows    []store.SpeedRow
	Chart   chart
	CSV     string
	Fig     store.Figures
	Diag    []int64 // the stored reports' times, newest first
	Days    int
	// Conflicts are the rows waiting in row_conflict (brief S-13 5.3: the page marks the box).
	Conflicts int64
	Waiting   []store.ConflictRow // the oldest of them, at most store.MaxConflictShown
	Audit     auditData
}

func (h *Handler) box(w http.ResponseWriter, r *http.Request, l lang, uid string) {
	b, found, err := h.o.Store.Box(uid)
	if err != nil || !found {
		h.notFound(w, l)
		return
	}
	form := parseFilter(r.URL.Query())
	rows, err := h.o.Store.Speedtests(uid, form.filter(), store.MaxSpeedRow)
	if err != nil {
		h.message(w, http.StatusServiceUnavailable, l, kBusy)
		return
	}
	engines, _ := h.o.Store.Engines(uid)
	fig, err := h.o.Store.BoxFigures(uid, h.nowMs())
	diag, err2 := h.o.Store.DiagTimes(uid)
	conflicts, err3 := h.o.Store.Conflicts(uid)
	waiting, err4 := h.o.Store.ConflictRows(uid)
	audit, err5 := h.auditOf(uid)
	if err != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil {
		h.message(w, http.StatusServiceUnavailable, l, kBusy)
		return
	}
	p := newPage(l, boxPrefix+uid+form.query(), kBox)
	p.Data = boxData{Box: b, Form: form, Engines: engines, Rows: rows, Chart: chartOf(rows),
		CSV: boxPrefix + uid + csvSuffix, Fig: fig, Diag: diag, Days: store.FigureDays, Conflicts: conflicts,
		Waiting: waiting, Audit: audit}
	h.render(w, http.StatusOK, "box", p)
}

// funcs are the templates' helpers: figures with their unit, "--" for what was not measured
// (never 0), times in UTC with the zone named.
func funcs() template.FuncMap {
	return template.FuncMap{
		"mbps": func(c store.Cell) string { return scaled(c, 1e6, " Mbit/s") },
		"ms":   func(c store.Cell) string { return scaled(c, 1e3, " ms") },
		"when": func(c store.Cell) string { return whenCell(c) },
		"at":   func(ms int64) string { return whenMs(ms) },
		"text": func(c store.Cell) string { return shown(c) },
		"n":    func(n int) string { return strconv.Itoa(n) },
		"i64":  func(n int64) string { return strconv.FormatInt(n, 10) },
		"raw":  func(c store.Cell) string { return scaled(c, 1, "") },
		"rep":  strings.ReplaceAll,
	}
}

func scaled(c store.Cell, div float64, unit string) string {
	if c.Null || c.Text == "" {
		return "--"
	}
	return strconv.FormatFloat(c.Num/div, 'f', 1, 64) + unit
}

func whenCell(c store.Cell) string {
	if c.Null || !c.Int {
		return "--"
	}
	return whenMs(int64(c.Num))
}

func whenMs(ms int64) string {
	if ms <= 0 {
		return "--"
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 MST")
}

// shown is a stored text cut to 120 characters for a table cell (a Python-made row may be any
// length); html/template escapes it.
func shown(c store.Cell) string {
	if c.Null || c.Text == "" {
		return "--"
	}
	if r := []rune(c.Text); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return c.Text
}
