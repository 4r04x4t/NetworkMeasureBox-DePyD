//go:build !router

package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"nmb/internal/web/ui"
)

// Answers, and the reading of a request's query and body.

const (
	// cspShell is the policy of the shell and the pages (F-04e 4.2); cspPlain of every other
	// answer, which loads nothing at all.
	cspShell = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; " +
		"font-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'"
	cspPlain     = "default-src 'none'; frame-ancestors 'none'"
	cacheForever = "public, max-age=31536000, immutable"
	cacheCheck   = "no-cache"
	gzipFrom     = 1024 // API answers larger than this are compressed when the client takes gzip
	typeBodyJSON = "application/json"
)

// securityHeaders are on every answer (F-04e 4.2).
func securityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	h.Set("Content-Security-Policy", cspPlain)
}

// input reads the query and, for a POST, the body by the route's declarations.
func (s *Server) input(x *exchange) *Error {
	var e *Error
	if x.query, e = parseQuery(x.r.URL.RawQuery, x.route.Query, x.route.Lang); e != nil {
		return e
	}
	if x.query.Has(paramLang) && s.cfg.UI.Lang(x.query.Str(paramLang), "") != x.query.Str(paramLang) {
		return &Error{Code: CodeNotAllowed, Key: keyUnknownLang, Detail: "lang: not a language of this build",
			Params: map[string]any{"field": paramLang}}
	}
	if x.r.Method != http.MethodPost {
		return nil
	}
	leave := s.bodies.enter(netip.AddrPortFrom(x.peer, 0), x.local)
	if leave == nil {
		return errCode(CodeOverloaded, "too many request bodies at once")
	}
	raw, e := s.readBody(x)
	leave()
	if e != nil {
		return e
	}
	if len(raw) > 0 {
		ctype, _, err := mime.ParseMediaType(x.r.Header.Get("Content-Type"))
		if err != nil || ctype != typeBodyJSON {
			return errCode(CodeUnsupportedMedia, "a body must be application/json")
		}
	}
	x.body, e = parseBody(raw, x.route.Body)
	return e
}

// readBody reads the body within the route's size limit and the body timer. The timer runs on
// the injected clock; when it fires, the connection's read deadline is set to a time long past.
func (s *Server) readBody(x *exchange) ([]byte, *Error) {
	limit := x.route.MaxBody
	if limit == 0 {
		limit = defaultMaxBody
	}
	tooLarge := &Error{Code: CodePayloadTooLarge, Detail: "the body is over the route's limit", Params: map[string]any{"max": limit}}
	if x.r.ContentLength > limit {
		return nil, tooLarge
	}
	rc := http.NewResponseController(x.w)
	stop := s.cfg.Clock.AfterFunc(bodyTimeout, func() { _ = rc.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	raw, err := io.ReadAll(http.MaxBytesReader(x.w, x.r.Body, limit))
	var over *http.MaxBytesError
	switch {
	case errors.As(err, &over):
		return nil, tooLarge
	case err != nil:
		return nil, errCode(CodeInvalid, "the body was not received")
	}
	return raw, nil
}

// writeJSON writes a handler's result. A value that cannot be encoded is a fault of the box.
func writeJSON(x *exchange, status int, v any) {
	if v == nil {
		v = struct{}{}
	}
	body, err := json.Marshal(v)
	if err != nil {
		x.fail(errCode(CodeInternal, "the answer could not be encoded"))
		return
	}
	if status == 0 {
		status = http.StatusOK
	}
	h := x.w.Header()
	h.Set("Content-Type", typeJSON)
	h.Set("Cache-Control", cacheNever)
	h.Set("Vary", "Accept-Encoding")
	if len(body) > gzipFrom && acceptsGzip(x.r) {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(body)
		if zw.Close() == nil {
			body = buf.Bytes()
			h.Set("Content-Encoding", "gzip")
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	x.w.WriteHeader(status)
	_, _ = x.w.Write(body)
}

// acceptsGzip reads Accept-Encoding: gzip is named and not with q=0.
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.TrimSpace(name) != "gzip" {
			continue
		}
		q := strings.TrimPrefix(strings.ReplaceAll(params, " ", ""), "q=")
		return q != "0" && q != "0.0" && q != "0.00" && q != "0.000"
	}
	return false
}

// pageLang is the language of a page: the lang parameter, else the owner's default ([web]
// language), else the browser's Accept-Language, else the build's default.
func (s *Server) pageLang(param, accept string) string {
	if s.cfg.Language != nil && s.cfg.UI.Lang(param, "") == ui.DefaultLang && param != ui.DefaultLang {
		if own := s.cfg.Language(); own != "" && len(own) <= 16 {
			accept = own // a single tag: matched as Accept-Language matches, never echoed
		}
	}
	return s.cfg.UI.Lang(param, accept)
}

// servePage is the page route: the shell for a page address, the same document with 404 for
// an address that is no page (the shell shows its not-found view; REQ-RM-0055).
func servePage(s *Server, x *exchange) {
	status := http.StatusOK
	if x.r.URL.Path != "/index.html" && !s.cfg.UI.Page(x.r.URL.Path) {
		status = http.StatusNotFound
	}
	lang := s.pageLang(x.query.Str(paramLang), x.r.Header.Get("Accept-Language"))
	h := x.w.Header()
	h.Set("Content-Security-Policy", cspShell)
	h.Set("Cache-Control", cacheCheck)
	h.Set("Vary", "Accept-Language, Accept-Encoding")
	writeFile(x, s.cfg.UI.Shell(lang), status)
}

// serveAsset is a content-hashed file of the build list: cached for good, 304 when the client
// has it (REQ-RM-0040). Nothing of the address is joined to a path: it is a key of the list.
func serveAsset(s *Server, x *exchange) {
	a, ok := s.cfg.UI.Asset(x.r.URL.Path)
	if !ok {
		x.fail(errCode(CodeNotFound, "no such file"))
		return
	}
	h := x.w.Header()
	h.Set("Cache-Control", cacheForever)
	h.Set("Vary", "Accept-Encoding")
	writeFile(x, a, http.StatusOK)
}

// writeFile writes an embedded file: 304 for a matching If-None-Match, its stored gzip form
// when the client takes gzip, else unpacked.
func writeFile(x *exchange, f ui.Asset, status int) {
	h := x.w.Header()
	h.Set("ETag", f.ETag)
	if status == http.StatusOK && matchETag(x.r.Header.Get("If-None-Match"), f.ETag) {
		x.w.WriteHeader(http.StatusNotModified)
		return
	}
	body := f.Gzip
	if acceptsGzip(x.r) {
		h.Set("Content-Encoding", "gzip")
	} else if body = gunzip(f.Gzip); body == nil {
		h.Del("ETag")
		x.fail(errCode(CodeInternal, "an embedded file could not be read"))
		return
	}
	h.Set("Content-Type", f.Type)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	x.w.WriteHeader(status)
	_, _ = x.w.Write(body)
}

func gunzip(b []byte) []byte {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		return nil
	}
	return out
}

// matchETag reports whether an If-None-Match value names the tag ("*" matches any).
func matchETag(header, etag string) bool {
	if header == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		if p := strings.TrimSpace(part); p == etag || p == "*" {
			return true
		}
	}
	return false
}
