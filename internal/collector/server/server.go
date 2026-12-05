//go:build !router

// Package server is the collector's HTTP side (brief S-13 5.1, 5.7, 5.8): its own router that
// matches paths byte for byte, the box routes of protocol 1 with their framing rules, limits
// and refusals, and /health. Every request is hostile input from the internet: nothing of it is
// echoed, logged as text or used in a path.
package server

import (
	"crypto/tls"
	"io"
	"log"
	"net/http"
	"net/netip"
	"time"

	"nmb/internal/clock"
	"nmb/internal/collector/logstore"
	"nmb/internal/collector/settings"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
	obslog "nmb/internal/obs/log"
)

// Defaults of the limits (brief 5.8; each one an operator setting through Options).
const (
	DefaultBodyBudget = 64 << 20
	DefaultDrainMax   = 64 << 20
	decodeSlots       = 4
	drainSlots        = 8
	waitBound         = 8 * time.Second // all waits before an answer together
	drainWait         = 5 * time.Second
	lockoutAfter      = 20 // requests without a valid token from one address ...
	lockoutWindow     = 10 * time.Minute
	lockoutFor        = 10 * time.Minute
	rateWindow        = time.Minute
	perBoxPerMinute   = 40
	oneBoxPerMinute   = 60
	tokenCeiling      = 6000
	retryRate         = "60"
	retryBusy         = "30"
)

// Options are what a Server is made with.
type Options struct {
	Clock    clock.Clock
	Settings *settings.Holder
	Store    *store.Store
	Log      *obslog.Logger
	// MaxBody is the largest ingest body (default and most: wire.MaxIngestBody).
	MaxBody int64
	// BodyBudget is the room for bodies in memory together; MaxBody is at most an eighth of it.
	BodyBudget int64
	// TrustProxy is the one proxy address whose X-Forwarded-For is read (rightmost entry).
	TrustProxy netip.Addr
	// Space reads the data folder's free space; nil: never short.
	Space Space
	// Logs keeps the log lines of native boxes (brief 7.3); nil: the log kind is refused.
	Logs    *logstore.Store
	LogCaps logstore.Caps
	// Scrub is the server's shape scrub of log lines (brief 12.4); nil: none.
	Scrub func(dst, src []byte) []byte
	// Pages answers every path that is not a box route or /health (the owner's view); nil: 404.
	Pages http.Handler
}

// Server answers the collector's routes.
type Server struct {
	o       Options
	bodies  *budget
	decodes *budget
	drains  *budget
	fails   *windows // requests without a valid token, per address
	tokRate *windows // requests per token
	boxRate *windows // requests per (token, box)
	flight  gauges   // requests in flight per token
	routes  map[string]route
	space   spaceCheck
}

type route struct {
	method string
	serve  func(*Server, http.ResponseWriter, *http.Request)
}

// New checks the options and builds the server.
func New(o Options) *Server {
	if o.MaxBody <= 0 || o.MaxBody > wire.MaxIngestBody {
		o.MaxBody = wire.MaxIngestBody
	}
	if o.BodyBudget < 8*o.MaxBody {
		o.BodyBudget = max(DefaultBodyBudget, 8*o.MaxBody)
	}
	s := &Server{o: o, bodies: newBudget(o.BodyBudget), decodes: newBudget(decodeSlots),
		drains: newBudget(drainSlots), fails: newWindows(o.Clock, lockoutWindow),
		tokRate: newWindows(o.Clock, rateWindow), boxRate: newWindows(o.Clock, rateWindow)}
	s.space.read = o.Space
	s.routes = map[string]route{
		"/health":       {http.MethodGet, (*Server).health},
		wire.PathIngest: {http.MethodPost, (*Server).ingest},
		wire.PathPoll:   {http.MethodPost, (*Server).poll},
		wire.PathLogs:   {http.MethodPost, (*Server).logs},
	}
	return s
}

// ServeHTTP matches the request target byte for byte with the route table: nothing is cleaned,
// joined or redirected, so "//api/ingest", a trailing slash or a query is 404.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	if r.TLS != nil {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
	rt, ok := s.routes[r.RequestURI]
	if !ok && s.o.Pages != nil {
		s.o.Pages.ServeHTTP(w, r)
		return
	}
	if !ok {
		h.Set("Connection", "close")
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	rt.serve(s, w, r)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.o.Settings.Broken() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"ok": false}`))
		return
	}
	_, _ = w.Write([]byte(`{"ok": true}`))
}

// PeerKey is the request's address key for the per-address rules (the owner's login uses it).
func (s *Server) PeerKey(r *http.Request) string {
	k, _ := s.peer(r)
	return k
}

// peer is the client's address key for the per-address rules; "" switches them off (a proxy on
// loopback without --trust-proxy would otherwise lock everyone out at once).
func (s *Server) peer(r *http.Request) (key, source string) {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return "", ""
	}
	a := ap.Addr().Unmap()
	if s.o.TrustProxy.IsValid() && a == s.o.TrustProxy {
		if f, ok := rightmostForwarded(r.Header.Values("X-Forwarded-For")); ok {
			return addrKey(f), f.String()
		}
		return "", a.String()
	}
	if a.IsLoopback() {
		return "", a.String()
	}
	return addrKey(a), a.String()
}

func rightmostForwarded(vals []string) (netip.Addr, bool) {
	if len(vals) == 0 {
		return netip.Addr{}, false
	}
	last := vals[len(vals)-1]
	for i := len(last) - 1; i >= 0; i-- {
		if last[i] == ',' {
			last = last[i+1:]
			break
		}
	}
	a, err := netip.ParseAddr(trimSpace(last))
	return a.Unmap(), err == nil
}

func trimSpace(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t') {
		s = s[:len(s)-1]
	}
	return s
}

// HTTPServer is the http.Server with the deadlines and header bounds of brief 5.8; HTTP/2 off.
func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       120 * time.Second,
		WriteTimeout:      120*time.Second + waitBound + 30*time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
		TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){},
		ErrorLog:          log.New(io.Discard, "", 0), // a client's broken handshake is not news
	}
}
