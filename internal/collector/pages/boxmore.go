//go:build !router

package pages

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
)

// The rest of Python's box page (package GAPS-LAST): the figure cards, the diagnostics page
// (/box/<uid>/diagnostics?ts=) and the command page (/box/<uid>/command), whose form is the
// pages' only POST. A POST needs the owner's login like every page, and an Origin header that
// names this server: Basic credentials are sent by the browser on any site's form, so a
// request without that header, or with another origin, is refused (fail closed; Python asked
// the same of Origin or Referer).

// Paths and bounds of these pages.
const (
	diagSuffix = "/diagnostics"
	cmdSuffix  = "/command"
	maxForm    = 4096
	maxDiagMD  = 1 << 20 // characters of one report shown
)

// suffixed splits "/box/<uid><suffix>".
func suffixed(p, suffix string) (string, bool) {
	rest, ok := strings.CutSuffix(p, suffix)
	if !ok {
		return "", false
	}
	return boxUID(rest)
}

type diagData struct {
	UID   string
	Pick  int64
	Times []int64
	MD    string
}

func (h *Handler) diagnostics(w http.ResponseWriter, r *http.Request, l lang, uid string) {
	times, err := h.o.Store.DiagTimes(uid)
	if err != nil || len(times) == 0 {
		h.notFound(w, l)
		return
	}
	pick := times[0]
	if ts, err := strconv.ParseInt(r.URL.Query().Get("ts"), 10, 64); err == nil {
		for _, t := range times {
			if t == ts {
				pick = ts
			}
		}
	}
	md, found, err := h.o.Store.Diagnostics(uid, pick)
	if err != nil || !found {
		h.message(w, http.StatusServiceUnavailable, l, kBusy)
		return
	}
	if r := []rune(md); len(r) > maxDiagMD {
		md = string(r[:maxDiagMD]) + "…"
	}
	p := newPage(l, boxPrefix+uid+diagSuffix+"?ts="+strconv.FormatInt(pick, 10), kDiag)
	p.Data = diagData{UID: uid, Pick: pick, Times: times, MD: md}
	h.render(w, http.StatusOK, "diag", p)
}

type cmdData struct {
	UID      string
	RemoteOn bool
	Engines  []string
	Rows     []store.CommandRow
}

func (h *Handler) commandPage(w http.ResponseWriter, l lang, uid string, status int, msg key) {
	f, err := h.o.Store.BoxFigures(uid, h.nowMs())
	rows, err2 := h.o.Store.Commands(uid)
	if err != nil || err2 != nil {
		h.message(w, http.StatusServiceUnavailable, l, kBusy)
		return
	}
	p := newPage(l, boxPrefix+uid+cmdSuffix, kRemote)
	if msg != numKeys {
		p.Msg = l.t(msg)
	}
	p.Data = cmdData{UID: uid, RemoteOn: f.RemoteOn, Engines: wire.CommandEngines(), Rows: rows}
	h.render(w, status, "cmd", p)
}

// commandPost queues one command from the form, then shows the command page again.
func (h *Handler) commandPost(w http.ResponseWriter, r *http.Request, l lang, uid string) {
	if !sameOrigin(r) {
		h.message(w, http.StatusForbidden, l, kCrossSite)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if r.ParseForm() != nil {
		h.commandPage(w, l, uid, http.StatusBadRequest, kCmdRefused)
		return
	}
	c, ok := formCommand(r.PostForm)
	if !ok {
		h.commandPage(w, l, uid, http.StatusBadRequest, kCmdRefused)
		return
	}
	err := h.o.Store.QueueCommand(uid, c, h.nowMs())
	switch {
	case errors.Is(err, store.ErrRemoteOff), errors.Is(err, store.ErrQueueFull), errors.Is(err, store.ErrBadCommand):
		h.commandPage(w, l, uid, http.StatusConflict, kCmdRefused)
	case err != nil:
		h.message(w, http.StatusServiceUnavailable, l, kBusy)
	default:
		h.commandPage(w, l, uid, http.StatusOK, kQueued)
	}
}

// formCommand reads kind, engine and server_id (digits, at most 7, optional).
func formCommand(v url.Values) (wire.Command, bool) {
	c := wire.Command{Kind: v.Get("kind")}
	if c.Kind != wire.CmdSpeedtest {
		return c, c.Kind == wire.CmdDiagnostics || c.Kind == wire.CmdUpload
	}
	c.Engine = v.Get("engine")
	sid := strings.TrimSpace(v.Get("server_id"))
	if sid == "" {
		return c, true
	}
	n, err := strconv.ParseInt(sid, 10, 64)
	if err != nil || len(sid) > 7 || n <= 0 || strings.Trim(sid, "0123456789") != "" {
		return c, false
	}
	c.ServerID = n
	return c, true
}

// sameOrigin: exactly one Origin header, this request's scheme and Host.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Values("Origin")
	if len(o) != 1 || r.Host == "" {
		return false
	}
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	return o[0] == scheme+r.Host
}
