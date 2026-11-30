package lite

import (
	"bufio"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"nmb/internal/web/ui"
)

// Answers. Every answer carries the same security headers: a strict Content Security Policy (the
// pages have no inline script or style and load nothing from another origin), no sniffing, no
// framing, no referrer to other origins.

const securityHeaders = "X-Content-Type-Options: nosniff\r\n" +
	"Referrer-Policy: same-origin\r\n" +
	"X-Frame-Options: DENY\r\n" +
	"Cross-Origin-Opener-Policy: same-origin\r\n" +
	"Cross-Origin-Resource-Policy: same-origin\r\n" +
	"Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; " +
	"connect-src 'self'; font-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; object-src 'none'\r\n"

const (
	cacheForever = "public, max-age=31536000, immutable"
	cacheCheck   = "no-cache"
	cacheNever   = "no-store"
	typeJSON     = "application/json"
	apiPrefix    = "/api/"
	assetPrefix  = "/assets/"
	maxLimit     = 50
	defaultLimit = 20
)

// apiError is the one error body of the API (work plan section 7, point 1): a real status code,
// a code, a translation key and no detail from the request.
type apiError struct {
	status int
	text   string
	Code   string `json:"code"`
	Key    string `json:"key"`
}

var (
	errBadReq           = apiError{400, "Bad Request", "bad_request", "error.bad_request"}
	errNotFound         = apiError{404, "Not Found", "not_found", "error.not_found"}
	errNotAcceptable    = apiError{406, "Not Acceptable", "gzip_required", "error.bad_request"}
	errMethodNotAllowed = apiError{405, "Method Not Allowed", "method_not_allowed", "error.bad_request"}
	errMisdirected      = apiError{421, "Misdirected Request", "host_refused", "error.bad_request"}
	errHeaderTooLarge   = apiError{431, "Request Header Fields Too Large", "header_too_large", "error.bad_request"}
	errBusy             = apiError{503, "Service Unavailable", "busy", "error.busy"}
	errUnavailable      = apiError{503, "Service Unavailable", "unavailable", "error.unavailable"}
	// the login's (package S-01r)
	errLoginRequired = apiError{401, "Unauthorized", "login_required", "error.login_required"}
	errLoginFailed   = apiError{401, "Unauthorized", "login_failed", "error.login_failed"}
	errLoginLocked   = apiError{429, "Too Many Requests", "login_locked", "error.login_locked"}
	errLoginBusy     = apiError{429, "Too Many Requests", "login_busy", "error.busy"}
	errNoLogin       = apiError{503, "Service Unavailable", "no_login", "error.no_login"}
	errOrigin        = apiError{403, "Forbidden", "origin_refused", "error.bad_request"}
)

// ErrorKeys are the translation keys the server can answer with (a test holds them against the
// catalog).
func ErrorKeys() []string {
	keys := []string{errBadReq.Key, errNotFound.Key, errBusy.Key, errUnavailable.Key, errLoginRequired.Key, errLoginFailed.Key,
		errLoginLocked.Key, errNoLogin.Key, errReauthFailed.Key}
	for _, e := range actionErrors() {
		if !slices.Contains(keys, e.Key) {
			keys = append(keys, e.Key)
		}
	}
	slices.Sort(keys)
	return keys
}

// answer is one response.
type answer struct {
	status  int
	text    string
	ctype   string
	cache   string
	etag    string
	gzipped bool
	vary    string
	extra   string // whole header lines
	body    []byte
}

func write(w *bufio.Writer, req request, a answer) {
	_, _ = w.WriteString("HTTP/1.1 " + strconv.Itoa(a.status) + " " + a.text + "\r\n")
	header := func(name, value string) {
		if value != "" {
			_, _ = w.WriteString(name + ": " + value + "\r\n")
		}
	}
	header("Content-Type", a.ctype)
	header("Content-Length", strconv.Itoa(len(a.body)))
	header("Cache-Control", a.cache)
	header("ETag", a.etag)
	header("Vary", a.vary)
	if a.gzipped {
		header("Content-Encoding", "gzip")
	}
	if req.close {
		header("Connection", "close")
	}
	_, _ = w.WriteString(a.extra + securityHeaders + "\r\n")
	if !req.head {
		_, _ = w.Write(a.body)
	}
}

func writeError(w *bufio.Writer, req request, e apiError) {
	body, _ := json.Marshal(e)
	a := answer{status: e.status, text: e.text, ctype: typeJSON, cache: cacheNever, body: body}
	if e.status == errBusy.status {
		a.extra = "Retry-After: 2\r\n"
	}
	switch {
	case e.status == errMethodNotAllowed.status:
		a.extra = "Allow: GET, HEAD\r\n"
	case e == errLoginRequired:
		a.extra = clearCookie
	}
	write(w, req, a)
}

func writeJSON(w *bufio.Writer, req request, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		writeError(w, req, errUnavailable)
		return
	}
	write(w, req, answer{status: 200, text: "OK", ctype: typeJSON, cache: cacheNever, body: body})
}

// asset serves a hashed file: cached for good, 304 for a matching If-None-Match.
func (s *Server) asset(w *bufio.Writer, req request) {
	a, ok := s.cfg.UI.Asset(req.path)
	if !ok {
		writeError(w, req, errNotFound)
		return
	}
	s.file(w, req, a, answer{status: 200, text: "OK", cache: cacheForever})
}

// shell serves the shell document for a page address, in the request's language; an address
// that is no page gets the same document with 404 (the shell shows its not-found view). No
// redirect is ever sent, and nothing of the request goes into the answer.
//
// status 401 (no session: the shell shows its login view) is sent with no-store and no ETag
// match; 0 is 200, or 404 for an address that is no page (the login page is one).
func (s *Server) shell(w *bufio.Writer, req request, status int) {
	base := answer{status: 200, text: "OK", cache: cacheCheck, vary: "Accept-Language, Accept-Encoding"}
	switch {
	case status == errLoginRequired.status:
		base.status, base.text, base.cache = status, errLoginRequired.text, cacheNever
	case req.path != loginPath && !s.cfg.UI.Page(req.path):
		base.status, base.text = errNotFound.status, errNotFound.text
	}
	s.file(w, req, s.cfg.UI.Shell(s.cfg.UI.Lang(req.query["lang"], req.acceptLang)), base)
}

// file writes an embedded file: 304 when the client has it, else its gzip form. The files are
// kept compressed only and the router build carries no code to unpack them (it would cost about
// 15 KB of flash for clients that do not exist: every browser takes gzip), so a client that does
// not accept gzip gets 406 (docs/briefs/RT-WEB-1.md, parity table).
func (s *Server) file(w *bufio.Writer, req request, f ui.Asset, a answer) {
	a.ctype, a.etag = f.Type, f.ETag
	if a.vary == "" {
		a.vary = "Accept-Encoding"
	}
	if a.status == 200 && req.noneMatch != "" && matchETag(req.noneMatch, f.ETag) {
		a.status, a.text, a.body = 304, "Not Modified", nil
		a.ctype = ""
		writeNoBody(w, req, a)
		return
	}
	if req.gzip {
		a.gzipped, a.body = true, f.Gzip
		write(w, req, a)
		return
	}
	writeError(w, req, errNotAcceptable)
}

// writeNoBody writes an answer that has no body and no Content-Length (304).
func writeNoBody(w *bufio.Writer, req request, a answer) {
	_, _ = w.WriteString("HTTP/1.1 " + strconv.Itoa(a.status) + " " + a.text + "\r\nETag: " + a.etag + "\r\nCache-Control: " + a.cache + "\r\nVary: " + a.vary + "\r\n")
	if req.close {
		_, _ = w.WriteString("Connection: close\r\n")
	}
	_, _ = w.WriteString(securityHeaders + "\r\n")
}

// status is every topic's current value in one answer.
func (s *Server) status(w *bufio.Writer, req request) {
	view, ok := s.view()
	if !ok {
		writeError(w, req, errUnavailable)
		return
	}
	topics := map[string]json.RawMessage{}
	for name, value := range view {
		topics[name] = value
	}
	writeJSON(w, req, map[string]any{"topics": topics})
}

func (s *Server) view() (View, bool) {
	raw, err := s.cfg.Source.Record()
	if err != nil {
		return nil, false
	}
	view, err := BuildView(raw)
	return view, err == nil
}

// results is one page of speed test rows, newest first: limit 1..50 (20), before an id.
func (s *Server) results(w *bufio.Writer, req request) {
	limit, before := int64(defaultLimit), int64(0)
	var ok bool
	if v, has := req.query["limit"]; has {
		if limit, ok = count(v); !ok || limit < 1 || limit > maxLimit {
			writeError(w, req, errBadReq)
			return
		}
	}
	if v, has := req.query["before"]; has {
		if before, ok = count(v); !ok || before < 1 {
			writeError(w, req, errBadReq)
			return
		}
	}
	if s.cfg.Source.Results == nil {
		writeError(w, req, errUnavailable)
		return
	}
	page, err := s.cfg.Source.Results(before, int(limit))
	if errors.Is(err, ErrBusy) {
		writeError(w, req, errBusy)
		return
	}
	if err != nil {
		writeError(w, req, errUnavailable)
		return
	}
	if page.Rows == nil {
		page.Rows = []ResultRow{}
	}
	writeJSON(w, req, page)
}
