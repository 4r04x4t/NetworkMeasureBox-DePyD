//go:build !router

// Package server is the general web server (package S-01g, brief docs/briefs/S-01g.md, step
// S-01g-1): the transport of F-04e for the builds that link net/http (PC amd64, Raspberry Pi
// arm64, ARM v7). It holds the one route table, the roles, the session cookie and the CSRF
// token, the Host check, the strict reading of bodies and queries, the one error body, the
// rate and connection limits, the listener's fallbacks and the health answer. The router build
// keeps internal/web/lite and links nothing of this package.
//
// It measures nothing and reads no setting: every fact it needs comes through Config, and the
// handlers of the areas (status, speed, outages, ...) are added by their packages with
// Register. The password, the cookie and the CSRF token never reach a log, an error or a
// notice: the package logs nothing at all and counts events by kind only.
package server

import (
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/web/lite"
	"nmb/internal/web/login"
	"nmb/internal/web/ui"
)

// Time and size limits of F-04e 4.2.
const (
	headerTimeout = 10 * time.Second
	bodyTimeout   = 30 * time.Second
	writeTimeout  = 60 * time.Second
	idleTimeout   = 120 * time.Second
	// maxHeaderBytes: net/http adds 4,096 bytes of its own to Server.MaxHeaderBytes, so this
	// value makes the request line and headers end at 16 KiB.
	maxHeaderBytes = 16<<10 - 4096
	maxHeaders     = 64
	// topicStopWait bounds how long Close waits for the stream topics' sources to return.
	topicStopWait = 2 * time.Second
)

// Network is how far the network a request arrived on is trusted (F-04e 4.3.4).
type Network uint8

const (
	// NetUnknown counts as untrusted (fail closed).
	NetUnknown Network = iota
	NetUntrusted
	NetTrusted
)

// SessionAuth is the login the server asks: lite's Auth (internal/web/login's General is the
// one implementation), how long a session still lives, and the general build's factory login
// with its forced change (package S-01h).
type SessionAuth interface {
	lite.Auth
	// Left is the time until the session of token ends by its absolute limit; false when
	// token names no live session.
	Left(token string) (time.Duration, bool)
	// LoginFrom is Login where allowDefault says the request may use the factory default
	// (brief S-01h D5(a)).
	LoginFrom(peer netip.Addr, password []byte, allowDefault bool) lite.LoginAnswer
	// MustChange: the session of token was opened under the factory default (D4).
	MustChange(token string) bool
	// Source is where the password comes from now.
	Source() login.Source
	// Change replaces the password of the session of token (D6).
	Change(peer netip.Addr, token string, current, next []byte, allowDefault bool) login.ChangeAnswer
}

// Config is everything the server uses. Clock, UI, Auth and Health are required.
type Config struct {
	Clock clock.Clock
	UI    *ui.UI
	Auth  SessionAuth
	// Health is the box's state for /api/health: one of the Health* codes.
	Health func() string
	// Trust says how far the network of a connection's local address is trusted. nil: only the
	// loopback is trusted (LoopbackOnly), so the UI is reached on the machine itself or
	// through a forwarded port.
	Trust func(local netip.AddrPort) Network
	// Interface names the interface a connection's local address belongs to and whether it is
	// listed in [web] trusted_interfaces (brief S-01h D5(a)); nil: unknown, and a Tailscale
	// address 100.64.0.0/10 never takes the factory default. It must come from the same
	// address-to-interface snapshot as Trust: NewInterfaceTrust builds both from one.
	Interface func(local netip.AddrPort) (name string, listed bool)
	// FirstStartOpen reports the first-start state (P-03); nil: never open.
	FirstStartOpen func() bool
	// PublicResults reports [web] public_results; nil: off.
	PublicResults func() bool
	// PublicPeer says whether a request without a session may see the public results: a client
	// of the box's own LAN, never one of the WAN or a VPN (package SMALLGAPS d); nil: nobody,
	// so the switch alone opens nothing.
	PublicPeer func(peer netip.Addr, local netip.AddrPort) bool
	// Names are the host names and address literals the box answers to besides localhost, the
	// loopback addresses and the address a connection arrived on; read on every request.
	Names func() []string
	// TLS, when set, makes Serve speak TLS (1.2 or later) and HTTP/2 on the listener.
	TLS *tls.Config
	// TLSFailed: TLS is switched on but could not start. The server then answers nothing but
	// the failure: 503 tls_failed on every address, no login and no session (fail closed).
	TLSFailed bool
	// Notice counts an event by kind (the Notice* codes); nil: not counted.
	Notice func(kind string)
	// Getuid is the process's user id; nil: os.Getuid. A server is never made as root.
	Getuid func() int
	// Jobs is the job store GET /api/jobs/{id} reads (F-04e 4.13); nil: no job is known.
	Jobs Jobs
	// Audit gets one line per accepted owner change the server itself makes (the password:
	// EventPasswordChanged); never a value. nil: not logged.
	Audit func(event string, names []string)
	// Language is the owner's default language of the pages ([web] language, a language tag;
	// "" or nil: not chosen). A page's lang parameter comes first; the browser's
	// Accept-Language is used only when the owner chose none.
	Language func() string
}

// LoopbackOnly trusts a connection whose local address is a loopback address and nothing else.
func LoopbackOnly(local netip.AddrPort) Network {
	if local.Addr().Unmap().IsLoopback() {
		return NetTrusted
	}
	return NetUntrusted
}

// Server is one web server; New makes it.
type Server struct {
	cfg Config
	// sessSecret keys Request.SessionKey (confirm.go); made once per process.
	sessSecret [sessionKeyLen]byte
	base       clock.Mono
	rates      rates
	bodies     *bodyGate // bodies being read at once (HTTP/2 streams included)
	cop        *http.CrossOriginProtection
	hub        *hub
	// writing counts the stream writes in progress (each has its 60-s timer armed)
	writing      atomic.Int64
	largestWrite atomic.Int64

	headerTimeout, idleTimeout, writeTimeout time.Duration

	mu     sync.Mutex
	table  []Route
	frozen bool
	closed bool
	srv    *http.Server
	ln     *limitListener

	streams   int            // open live streams
	streamsOf map[string]int // open live streams per session cookie
}

// New checks the configuration and builds the table of this package's own routes.
func New(cfg Config) (*Server, error) {
	if cfg.Clock == nil || cfg.UI == nil || cfg.Auth == nil || cfg.Health == nil {
		return nil, errors.New("web: clock, UI, login and health source are required")
	}
	if cfg.Getuid == nil {
		cfg.Getuid = os.Getuid
	}
	if cfg.Getuid() == 0 {
		return nil, errors.New("web: the web server does not run as root")
	}
	if cfg.TLS != nil && cfg.TLSFailed {
		return nil, errors.New("web: TLS is either set or failed, not both")
	}
	if cfg.Trust == nil {
		cfg.Trust = LoopbackOnly
	}
	if cfg.Notice == nil {
		cfg.Notice = func(string) {}
	}
	s := &Server{cfg: cfg, sessSecret: newSessionSecret(), base: cfg.Clock.Mono(), rates: newRates(), bodies: newBodyGate(cfg.Trust), cop: http.NewCrossOriginProtection(),
		headerTimeout: headerTimeout, idleTimeout: idleTimeout, writeTimeout: writeTimeout,
		hub: newHub(cfg.Clock, cfg.Notice), streamsOf: map[string]int{}}
	for _, rt := range append(s.ownRoutes(), s.streamRoute(), s.jobsRoute()) {
		if err := s.add(rt); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Server) now() time.Duration { return s.cfg.Clock.Mono().Sub(s.base) }

// Serve answers connections of ln until Close; the route table is frozen from here on. It
// returns nil after Close.
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	if s.srv != nil {
		s.mu.Unlock()
		return errors.New("web: the server serves already")
	}
	s.frozen = true
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true) // with TLS only: unencrypted HTTP/2 stays off
	s.srv = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: s.headerTimeout,
		IdleTimeout:       s.idleTimeout,
		WriteTimeout:      s.writeTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		Protocols:         protocols,
		HTTP2:             &http.HTTP2Config{MaxConcurrentStreams: MaxStreamsPerConn},
		// "OPTIONS *" goes through the network and Host checks like every request
		DisableGeneralOptionsHandler: true,
		ErrorLog:                     log.New(io.Discard, "", 0), // net/http's lines name peers; nothing is logged here
	}
	s.ln = newLimitListener(ln, s.cfg.Clock, s.cfg.TLS == nil, s.cfg.Notice, s.cfg.Trust)
	srv, limited := s.srv, s.ln
	s.mu.Unlock()
	var err error
	if s.cfg.TLS != nil {
		srv.TLSConfig = s.cfg.TLS.Clone()
		srv.TLSConfig.MinVersion = max(srv.TLSConfig.MinVersion, tls.VersionTLS12)
		err = srv.ServeTLS(limited, "", "")
	} else {
		err = srv.Serve(limited)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Close ends the listener and every connection; a Serve that comes later returns at once.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	srv := s.srv
	s.mu.Unlock()
	if srv != nil {
		_ = srv.Close() // the connections first: their streams end and leave their topics
	}
	s.hub.close(topicStopWait)
}

// TopicRuns is the number of stream topic sources still running; after Close, a source that
// did not return to its ctx (a leak).
func (s *Server) TopicRuns() int { return s.hub.liveRuns() }

// OpenConns is the number of connections within the limits now (for the status).
func (s *Server) OpenConns() int {
	s.mu.Lock()
	ln := s.ln
	s.mu.Unlock()
	if ln == nil {
		return 0
	}
	return ln.open()
}

// exchange is one request on its way through the checks.
type exchange struct {
	w       http.ResponseWriter
	r       *http.Request
	api     bool
	local   netip.AddrPort
	peer    netip.Addr
	trusted bool
	cookie  string // the session cookie's value when it has the right form
	token   string // the same session as the login package names it
	session bool
	route   *Route
	vars    map[string]string
	query   Values
	body    Values
}

func (x *exchange) fail(e *Error) {
	if x.api {
		writeError(x.w, e)
		return
	}
	writeErrorPage(x.w, e)
}

// ServeHTTP answers one request: the checks in their order, then the route.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	x := &exchange{w: w, r: r, api: len(r.URL.Path) >= len(apiPrefix) && r.URL.Path[:len(apiPrefix)] == apiPrefix}
	defer s.recovered(x)
	securityHeaders(w.Header())
	x.peer = addrOf(r.RemoteAddr)
	x.local = localOf(r)
	if e := s.admit(x); e != nil {
		x.fail(e)
		return
	}
	if e := s.input(x); e != nil {
		x.fail(e)
		return
	}
	s.run(x)
}

// recovered turns a handler's panic into 500 "internal" and a count; nothing of it is shown.
func (s *Server) recovered(x *exchange) {
	p := recover()
	if p == nil {
		return
	}
	if p == http.ErrAbortHandler {
		panic(p)
	}
	s.cfg.Notice(NoticePanic)
	x.fail(errCode(CodeInternal, "a fault of the box"))
}

// admit runs the checks that do not read the body: TLS state, network, Host, the table, the
// session, the role, the rate and CSRF.
func (s *Server) admit(x *exchange) *Error {
	if s.cfg.TLSFailed {
		return errCode(CodeTLSFailed, "TLS is switched on but could not start")
	}
	f := lookup(s.table, x.r.Method, x.r.URL.Path)
	x.route, x.vars = f.route, f.vars
	if e := s.network(x); e != nil {
		return e
	}
	var names []string
	if s.cfg.Names != nil {
		names = s.cfg.Names()
	}
	switch {
	case !hostAllowed(x.r.Host, x.local.Addr(), names):
		return errCode(CodeHost, "the Host header does not name this box")
	case headerCount(x.r.Header) > maxHeaders:
		return errCode(CodeInvalid, "more than 64 headers")
	case f.route == nil && f.allow != "":
		return &Error{Code: CodeMethodNotAllowed, Detail: "the address does not take this method", allow: f.allow}
	case f.route == nil:
		return errCode(CodeNotFound, "no such address")
	}
	s.session(x)
	if e := s.mustChange(x); e != nil {
		return e
	}
	if e := s.role(x); e != nil {
		return e
	}
	key := addrKey(x.peer)
	if x.session {
		key = sessionKey(x.cookie)
	}
	if e := s.rates.check(x.route.Rate, key, s.now()); e != nil {
		return e
	}
	if x.r.Method == http.MethodPost {
		return s.csrf(x)
	}
	return nil
}

// network refuses a request from a network that is not trusted (F-04e 4.3.4), every role
// included, except the A and S routes while the first start is open.
func (s *Server) network(x *exchange) *Error {
	if x.peer.IsValid() && x.local.IsValid() {
		x.trusted = s.cfg.Trust(x.local) == NetTrusted
	}
	if x.trusted {
		return nil
	}
	open := s.cfg.FirstStartOpen != nil && s.cfg.FirstStartOpen()
	if open && x.route != nil && (x.route.Role == RoleAnyone || x.route.Role == RoleFirstStart) {
		return nil
	}
	return errCode(CodeUntrustedNetwork, "the request came from a network that is not trusted")
}

// mustChange is the gate of brief S-01h D4, D13: a session opened under the factory default
// reaches only the routes marked AllowMustChange. Any other route that needs a session is
// refused with password_change_required; one that does not (A, or P while public results are
// on) is served as if the request had no session.
func (s *Server) mustChange(x *exchange) *Error {
	if !x.session || x.route.AllowMustChange || !s.cfg.Auth.MustChange(x.token) {
		return nil
	}
	x.session = false
	if s.needsSession(x) {
		return errCode(CodePasswordChangeRequired, "the password must be changed first")
	}
	x.cookie, x.token = "", ""
	return nil
}

// needsSession: the request's route needs a session now.
func (s *Server) needsSession(x *exchange) bool {
	rt := x.route
	if rt.Role == RolePublic {
		return !s.publicOpen(x)
	}
	return rt.Role == RoleOwner || rt.Role == RoleFirstStart
}

// publicOpen: public results are switched on and the peer is a LAN client.
func (s *Server) publicOpen(x *exchange) bool {
	return s.cfg.PublicResults != nil && s.cfg.PublicResults() && s.cfg.PublicPeer != nil && s.cfg.PublicPeer(x.peer, x.local)
}

// role refuses a route that needs a session when the request has none.
func (s *Server) role(x *exchange) *Error {
	need := s.needsSession(x)
	switch {
	case !need || x.session:
		return nil
	case x.cookie != "":
		return errCode(CodeSessionExpired, "the session has ended")
	}
	return errCode(CodeUnauthenticated, "a login is needed")
}

// run calls the route and writes its answer.
func (s *Server) run(x *exchange) {
	if x.route.raw != nil {
		x.route.raw(s, x)
		return
	}
	req := &Request{Ctx: x.r.Context(), RouteID: x.route.ID, Peer: x.peer, Session: x.session,
		Query: x.query, Body: x.body, Path: x.vars, Local: localOf(x.r).Addr().Unmap().WithZone("")}
	s.bindSession(req, x)
	a := x.route.Handler(req)
	if a.Err != nil {
		x.fail(a.Err)
		return
	}
	if a.location != "" {
		x.w.Header().Set("Location", a.location)
	}
	if d, ok := a.Body.(Document); ok {
		writeDocument(x, d)
		return
	}
	writeJSON(x, a.Status, a.Body)
}

func headerCount(h http.Header) int {
	n := 1 // Host, which net/http keeps apart
	for _, values := range h {
		n += len(values)
	}
	return n
}

// addrOf is the address of a "host:port" text, the zero address when it is none.
func addrOf(hostPort string) netip.Addr {
	ap, err := netip.ParseAddrPort(hostPort)
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap().WithZone("")
}

// localOf is the local address a request's connection arrived on, with its zone.
func localOf(r *http.Request) netip.AddrPort {
	a, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	return addrPortOf(a)
}
