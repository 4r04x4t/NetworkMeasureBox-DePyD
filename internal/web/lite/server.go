// Package lite is the read-only web server of the router build (package RT-WEB-1): the Web UI
// of roadmap 4.4A for the measuring subset, served by nmbd itself from the files it carries
// (internal/web/ui) and from data the daemon already holds. It is written on a plain listener,
// without net/http (the router build links none: tools/router/deps.sh), and does only what its
// pages need: GET and HEAD, the shell for every page address, hashed assets with ETag and 304,
// three JSON answers under /api/ and one Server-Sent Events stream that sends changes only.
// Every address but the login page, the login and the hashed files needs a session of the
// login (package S-01r, routes.go). The POSTs are login, logout and the four actions of package
// RT-WEB-2 (actions.go): start and stop a speed test, save and reset the speed settings.
//
// Of itself it changes nothing: no request reaches a file name or a command, and what an action
// does is the daemon's (Config.Actions; nil: no action). It never blocks
// the daemon: every connection has its own goroutine, bounded in number, reading and writing
// under timers, and a panic in one of them ends that connection and is counted.
package lite

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/web/ui"
)

// Limits and timers.
const (
	// DefaultMaxConns bounds the open connections (the init script gives nmbd 64 descriptors).
	DefaultMaxConns = 8
	// DefaultMaxStreams bounds the live streams among them.
	DefaultMaxStreams = 4
	idleTimeout       = 15 * time.Second // without a whole request
	writeTimeout      = 10 * time.Second // for one answer or one stream write
	maxRequests       = 100              // on one connection
	writeBuffer       = 2048
	// the wait after a failed accept: doubled from acceptWaitMin up to acceptWaitMax
	acceptWaitMin = 5 * time.Millisecond
	acceptWaitMax = time.Second
)

// Notice kinds (counted by the daemon, never per request in the log).
const (
	NoticeRefusedPeer = "web_peer_refused"
	NoticeBusy        = "web_busy"
	NoticePanic       = "web_panic"
	NoticeBadRequest  = "web_bad_request"
	// NoticeAcceptFailed: an accept failed; the server waits and accepts again
	NoticeAcceptFailed = "web_accept_failed"
)

// OutageRow is one outage as the pages show it.
type OutageRow struct {
	ID         int64  `json:"id,omitempty"`
	StartTS    int64  `json:"start_ts"`
	EndTS      int64  `json:"end_ts,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	Cause      string `json:"cause"`
	End        string `json:"end,omitempty"`
	Clock      string `json:"clock,omitempty"`
	Lost       int64  `json:"lost"`
}

// OutageList is the answer of /api/outages: the open outage first, then newest first.
type OutageList struct {
	Store string      `json:"store,omitempty"`
	Rows  []OutageRow `json:"rows"`
}

// ResultRow is one speed test row as the pages show it: no address of the box, of its network
// or of the server (the page is open to the LAN without a login).
type ResultRow struct {
	ID      int64  `json:"id"`
	TS      int64  `json:"ts,omitempty"`
	Trigger string `json:"trigger,omitempty"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	DownBps *int64 `json:"down_bps,omitempty"`
	UpBps   *int64 `json:"up_bps,omitempty"`
	PingUs  *int64 `json:"ping_us,omitempty"`
	Server  string `json:"server,omitempty"`
	Engine  string `json:"engine,omitempty"`
}

// ResultPage is the answer of /api/speed/results: newest first.
type ResultPage struct {
	Rows []ResultRow `json:"rows"`
	More bool        `json:"more"`
}

// Source is what the daemon gives the server; every call must be safe from any goroutine and
// must not wait for the daemon's loop.
type Source struct {
	// Record is the current status record, encoded (nmb-status/1).
	Record func() ([]byte, error)
	// Watch delivers each record the daemon publishes until stop is called; a nil channel or a
	// closed one means no live data.
	Watch func() (records <-chan []byte, stop func())
	// Outages is the outage list; nil: the build keeps none.
	Outages func() OutageList
	// Results is one page of speed test rows with an id below before (0: the newest); nil: none.
	Results func(before int64, limit int) (ResultPage, error)
	// History is the ping history of hours UTC hours from from in buckets of step minutes
	// (history.go); nil: none.
	History func(from int64, hours, step int) (HistoryPage, error)
}

// ErrBusy is what a Results source returns when it will not read now (its read rate is used
// up): the client gets 503 busy with Retry-After, the daemon's store is not touched.
var ErrBusy = errors.New("lite: source busy")

// Config is everything the server uses.
type Config struct {
	Clock  clock.Clock
	UI     *ui.UI
	Source Source
	// PeerOK decides whether a connection is taken; nil: PrivatePeer.
	PeerOK func(net.Addr) bool
	// Auth is the login every request but the open ones is checked against (package S-01r);
	// it is required: a server without one is not made.
	Auth Auth
	// Actions is what the pages may do (package RT-WEB-2, actions.go); nil: nothing, the action
	// routes answer 404.
	Actions Actions
	// Router is the router's own settings (package RTUI3, routercfg.go); nil: the routes answer 404.
	Router Router
	// Notice counts an event of the kinds above; nil: not counted.
	Notice               func(kind string)
	MaxConns, MaxStreams int
	heartbeat, memEvery  time.Duration // the tests' seams; zero: the defaults of stream.go
}

// Listener is what Serve takes connections from: a net.Listener. The daemon's package names it
// by this name; it opens no socket itself (the profile in cmd/nmbd does, internal/routerd's
// TestNoNetworkAndNoProcess holds that).
type Listener = net.Listener

// Server is one web server.
type Server struct {
	cfg     Config
	routes  []routeEntry
	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	streams int
	closed  bool
	ln      net.Listener
	wg      sync.WaitGroup
	ctx     context.Context // ends at Close: the accept loop's waits end with it
	cancel  context.CancelFunc
}

// New checks the configuration.
func New(cfg Config) (*Server, error) {
	if cfg.Clock == nil || cfg.UI == nil || cfg.Source.Record == nil || cfg.Auth == nil {
		return nil, errors.New("lite: clock, UI, record source and login are required")
	}
	if cfg.PeerOK == nil {
		cfg.PeerOK = PrivatePeer
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = DefaultMaxConns
	}
	if cfg.MaxStreams <= 0 {
		cfg.MaxStreams = DefaultMaxStreams
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{cfg: cfg, routes: routes(), conns: map[net.Conn]struct{}{}, ctx: ctx, cancel: cancel}, nil
}

// PrivatePeer takes a peer whose address is private (RFC 1918, RFC 4193 fc00::/7), link-local
// unicast (169.254/16, fe80::/10) or loopback: the sources the image's ssh rule takes. Owner
// decision B (2026-11-28): the page is for the LAN and for the home network on the WAN side
// (today 192.168.8.0/24), by this rule and never by a named subnet. Everything else is refused:
// public, unspecified, the shared space 100.64/10, NAT64 and IPv4-compatible forms, fec0::/10,
// multicast and broadcast. The fw4 include (tools/router/files/etc/nmbd/fw4-ports.nft) holds the
// same rule; this is the second lock.
func PrivatePeer(a net.Addr) bool {
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return false
	}
	ip := ap.Addr().Unmap()
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLoopback()
}

func (s *Server) notice(kind string) {
	if s.cfg.Notice != nil {
		s.cfg.Notice(kind)
	}
}

// Serve takes connections from ln until Close; it returns nil after Close and the listener's
// error otherwise.
func (s *Server) Serve(ln Listener) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ln.Close()
	}
	s.ln = ln
	s.mu.Unlock()
	var wait time.Duration
	for {
		c, err := ln.Accept()
		if err == nil {
			wait = 0
			s.take(c)
			continue
		}
		if s.isClosed() {
			return nil
		}
		if errors.Is(err, net.ErrClosed) {
			return err // the listener was closed under the server: nothing more will come
		}
		// round 2, finding b: a failed accept (EMFILE under nofile 64, ECONNABORTED, ENOBUFS) ends
		// nothing; the server waits, longer each time up to acceptWaitMax, and accepts again
		s.notice(NoticeAcceptFailed)
		wait = min(max(2*wait, acceptWaitMin), acceptWaitMax)
		if s.cfg.Clock.Sleep(s.ctx, wait) != nil {
			return nil
		}
	}
}

func (s *Server) isClosed() bool {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	return closed
}

// take starts a connection's goroutine, or closes it: a peer outside the LAN without a word, a
// connection over the bound with a short 503.
func (s *Server) take(c net.Conn) {
	if !s.cfg.PeerOK(c.RemoteAddr()) {
		s.notice(NoticeRefusedPeer)
		_ = c.Close()
		return
	}
	s.mu.Lock()
	full := s.closed || len(s.conns) >= s.cfg.MaxConns
	if !full {
		s.conns[c] = struct{}{}
		s.wg.Add(1)
	}
	s.mu.Unlock()
	if full {
		s.notice(NoticeBusy)
		stop := s.cfg.Clock.AfterFunc(writeTimeout, func() { _ = c.Close() })
		w := bufio.NewWriterSize(c, writeBuffer)
		writeError(w, request{close: true}, errBusy)
		_ = w.Flush()
		stop()
		_ = c.Close()
		return
	}
	go s.handle(c)
}

// handle serves one connection: request after request until it ends, asks to end, or a timer
// closes it.
func (s *Server) handle(c net.Conn) {
	defer func() {
		if recover() != nil {
			s.notice(NoticePanic)
		}
		_ = c.Close()
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		s.wg.Done()
	}()
	br := bufio.NewReaderSize(c, readBuffer)
	w := bufio.NewWriterSize(c, writeBuffer)
	for range maxRequests {
		stop := s.cfg.Clock.AfterFunc(idleTimeout, func() { _ = c.Close() })
		req, err := readRequest(br, s.bodyLimit)
		stop()
		if err != nil {
			s.refuse(c, w, err)
			return
		}
		if br.Buffered() > 0 { // no pipelining: one answer per read
			req.close = true
		}
		stop = s.cfg.Clock.AfterFunc(writeTimeout, func() { _ = c.Close() })
		streaming := s.route(c, br, w, req, stop)
		err = w.Flush()
		stop()
		if streaming || err != nil || req.close {
			return
		}
	}
}

// refuse answers a request that could not be read, when there is something to answer.
func (s *Server) refuse(c net.Conn, w *bufio.Writer, err error) {
	var e apiError
	switch {
	case errors.Is(err, errMethod):
		e = errMethodNotAllowed
	case errors.Is(err, errTooLarge):
		e = errHeaderTooLarge
	case errors.Is(err, errBadRequest):
		e = errBadReq
	default:
		return // the client went away, or the idle timer closed the connection
	}
	s.notice(NoticeBadRequest)
	stop := s.cfg.Clock.AfterFunc(writeTimeout, func() { _ = c.Close() })
	writeError(w, request{close: true}, e)
	_ = w.Flush()
	stop()
}

// Close stops the listener and every connection and waits for their goroutines.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	s.cancel()
	ln := s.ln
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	s.wg.Wait()
}

// Conns is the number of open connections and of live streams among them.
func (s *Server) Conns() (conns, streams int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns), s.streams
}
