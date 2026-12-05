//go:build !router

// Package pages is the collector owner's web view (brief S-13 4.6, 5.6, slice 2): the box list
// with search, one box's speed tests with filters and a chart, and the CSV export; since
// GAPS-LAST also the figure cards, the diagnostics reports and the command page, whose form
// (same-origin only, boxmore.go) is the one post that changes the database. Every page is behind the owner's
// login (HTTP Basic, user admin, as the Python pages), in 11 languages, with no script at all
// (Content-Security-Policy default-src 'none'), the chart an inline SVG.
package pages

import (
	"context"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"nmb/internal/collector/auth"
	"nmb/internal/collector/logstore"
	"nmb/internal/collector/settings"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
)

// Paths of the pages.
const (
	PathCSS   = "/assets/collector.css"
	boxPrefix = "/box/"
	csvSuffix = "/speedtests.csv"
	maxQuery  = 200 // bytes of a search
)

// Options are what the pages are made with.
type Options struct {
	Store    *store.Store
	Logs     *logstore.Store // the box log lines; nil: the page answers 404
	Settings *settings.Holder
	Gate     *auth.Gate
	// Peer gives the request's address key for the login limit.
	Peer func(*http.Request) string
	// Now is the wall clock of the figure cards and of a queued command (required).
	Now func() time.Time
}

// nowMs is the pages' wall time in Unix milliseconds.
func (h *Handler) nowMs() int64 {
	return h.o.Now().UnixMilli()
}

// Handler serves the pages.
type Handler struct {
	o    Options
	tmpl *template.Template
}

// New makes the handler.
func New(o Options) *Handler { return &Handler{o: o, tmpl: parseTemplates()} }

// Owns says whether path is one of the pages' (the server's router asks before 404).
func Owns(path string) bool {
	return path == "/" || path == PathCSS || strings.HasPrefix(path, boxPrefix)
}

// ServeHTTP checks method, path form and login, then answers the page.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setHeaders(w.Header())
	if !Owns(r.URL.Path) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	post := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, cmdSuffix)
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !post {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == PathCSS {
		serveCSS(w)
		return
	}
	l := pickLang(r.URL.Query().Get("lang"), r.Header.Get("Accept-Language"))
	if !h.login(w, r, l) {
		return
	}
	h.route(w, r, l)
}

func (h *Handler) route(w http.ResponseWriter, r *http.Request, l lang) {
	p := r.URL.Path
	switch {
	case r.URL.RawPath != "" || strings.Contains(p, "//"):
		h.notFound(w, l)
	case p == "/":
		h.list(w, r, l)
	case strings.HasSuffix(p, csvSuffix):
		if uid, ok := boxUID(strings.TrimSuffix(p, csvSuffix)); ok {
			h.csv(w, uid)
			return
		}
		h.notFound(w, l)
	default:
		h.boxRoute(w, r, l, p)
	}
}

// boxRoute serves /box/<uid>, its diagnostics and its command page (GET, and POST there only).
func (h *Handler) boxRoute(w http.ResponseWriter, r *http.Request, l lang, p string) {
	if uid, ok := suffixed(p, diagSuffix); ok && r.Method != http.MethodPost {
		h.diagnostics(w, r, l, uid)
		return
	}
	if uid, ok := suffixed(p, logsSuffix); ok && r.Method != http.MethodPost {
		h.logsPage(w, r, l, uid)
		return
	}
	if uid, ok := suffixed(p, cmdSuffix); ok {
		if _, found, err := h.o.Store.Box(uid); err != nil || !found {
			h.notFound(w, l)
		} else if r.Method == http.MethodPost {
			h.commandPost(w, r, l, uid)
		} else {
			h.commandPage(w, l, uid, http.StatusOK, numKeys)
		}
		return
	}
	if uid, ok := boxUID(p); ok && r.Method != http.MethodPost {
		h.box(w, r, l, uid)
		return
	}
	h.notFound(w, l)
}

// boxUID takes "/box/<uid>" with an id that passes the strict rule (a stored foreign id is
// never reachable by a URL, brief 6.3 point 6).
func boxUID(p string) (string, bool) {
	uid, ok := strings.CutPrefix(p, boxPrefix)
	if !ok || !wire.BoxUIDValid([]byte(uid)) {
		return "", false
	}
	return uid, true
}

// login answers 401, 429 or 503 and false unless the request carries the owner's login.
func (h *Handler) login(w http.ResponseWriter, r *http.Request, l lang) bool {
	snap, ok := h.o.Settings.Current()
	if !ok {
		h.message(w, http.StatusServiceUnavailable, l, kBusy)
		return false
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	res, wait := h.o.Gate.Check(ctx, h.o.Peer(r), r.Header.Get("Authorization"), snap.AdminPassword)
	switch res {
	case auth.OK:
		return true
	case auth.Locked:
		w.Header().Set("Retry-After", strconv.FormatInt(int64(wait/time.Second)+1, 10))
		h.message(w, http.StatusTooManyRequests, l, kLocked)
	case auth.Busy:
		w.Header().Set("Retry-After", "5")
		h.message(w, http.StatusServiceUnavailable, l, kBusy)
	case auth.NoPassword:
		h.message(w, http.StatusServiceUnavailable, l, kNoPassword)
	default:
		w.Header().Set("WWW-Authenticate", `Basic realm="nmb-collector", charset="UTF-8"`)
		h.message(w, http.StatusUnauthorized, l, kLogin)
	}
	return false
}

func (h *Handler) notFound(w http.ResponseWriter, l lang) {
	h.message(w, http.StatusNotFound, l, kNotFound)
}

// setHeaders are the headers of every page (brief 5.6).
func setHeaders(hd http.Header) {
	hd.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; "+
		"frame-ancestors 'none'; base-uri 'none'")
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("Cache-Control", "no-store")
}
