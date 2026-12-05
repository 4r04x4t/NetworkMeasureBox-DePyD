//go:build !router

// Package iperfsrv is the box's own iPerf3 server (package G3c; Python's `iperf3 -s` behind
// /api/iperf/server*): the iPerf3 control protocol of internal/speed/iperf3/proto from the
// server's side, TCP only, one test at a time, for clients of the owner's own networks. It
// runs inside nmb-iperf3.service (see internal/iperfsrv/svc), never inside nmbd.
package iperfsrv

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed/iperf3/proto"
)

// Bounds of one connection.
const (
	cookieBound = 5 * time.Second // a new connection must send its cookie in this time
	maxConns    = 8 + MaxStreams  // connections being read at once; more are closed at once
	busyBound   = 2 * time.Second // the busy answer's write
	closeGrace  = 50 * time.Millisecond
)

// Deps are the server's outside parts.
type Deps struct {
	Clock   clock.Clock
	Allowed func(peer netip.Addr) bool       // LANPeer over the box's networks now
	CPU     func() (user, sys time.Duration) // the process's CPU time so far (nil: zero, reported as 0 %)
	Logf    func(code string)                // codes only, never an address
}

// Stats are the server's counts since it started; no peer address is kept.
type Stats struct {
	Tests     uint64 `json:"tests"`         // tests that ended with IPERF_DONE
	Failed    uint64 `json:"failed"`        // tests that began and did not end so
	Busy      uint64 `json:"busy_refused"`  // clients told the server is busy
	Refused   uint64 `json:"peers_refused"` // connections from outside the owner's networks
	Running   bool   `json:"running"`       // a test is running now
	LastEndTS int64  `json:"last_end_ts,omitempty"`
	LastCode  string `json:"last_code,omitempty"` // done, refused_params, ... of the last test
}

// Server serves tests on the listeners given to Serve.
type Server struct {
	d     Deps
	sem   chan struct{}
	mu    sync.Mutex
	cur   *test
	stats Stats
}

// New makes a server.
func New(d Deps) *Server {
	return &Server{d: d, sem: make(chan struct{}, maxConns)}
}

// Stats gives the counts.
func (s *Server) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stats
	st.Running = s.cur != nil
	return st
}

func (s *Server) log(code string) {
	if s.d.Logf != nil {
		s.d.Logf(code)
	}
}

// Serve accepts on ln until ctx ends or ln is closed; a running test ends with ctx.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		select {
		case s.sem <- struct{}{}:
		default:
			_ = c.Close() // too many half-open connections: nothing is read
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.handle(ctx, c)
		}()
	}
}

// handle reads the cookie and sends the connection to its place: a new test, a stream of the
// running test, or the busy answer.
func (s *Server) handle(ctx context.Context, c net.Conn) {
	released := false
	release := func() {
		if !released {
			released = true
			<-s.sem
		}
	}
	defer release()
	peer := addrOf(c)
	if s.d.Allowed == nil || !s.d.Allowed(peer) {
		s.count(func(st *Stats) { st.Refused++ })
		s.log("iperf3_peer_refused")
		_ = c.Close()
		return
	}
	var ck proto.Cookie
	_ = c.SetDeadline(s.d.Clock.Wall().Add(cookieBound))
	if _, err := io.ReadFull(c, ck[:]); err != nil || !ck.Valid() {
		_ = c.Close()
		return
	}
	t, isNew := s.route(c, ck, peer)
	switch {
	case t == nil:
		s.busy(c)
	case !isNew:
		return // a stream: the test owns it now
	default:
		release() // the test's control connection is not a pending read
		s.runTest(ctx, t)
	}
}

// route: the running test's stream, else the busy answer (nil), else a new test.
func (s *Server) route(c net.Conn, ck proto.Cookie, peer netip.Addr) (*test, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != nil {
		if s.cur.cookie == ck && s.cur.peer == peer && s.cur.addStream(c) {
			return s.cur, false
		}
		return nil, false
	}
	s.cur = newTest(s.d.Clock, c, ck, peer)
	return s.cur, true
}

// busy answers ACCESS_DENIED, as an upstream server with a test running.
func (s *Server) busy(c net.Conn) {
	s.count(func(st *Stats) { st.Busy++ })
	_ = c.SetDeadline(s.d.Clock.Wall().Add(busyBound))
	_ = proto.WriteState(c, proto.AccessDenied)
	_ = s.d.Clock.Sleep(context.Background(), closeGrace) // the byte reaches the client before the close
	_ = c.Close()
}

func (s *Server) runTest(ctx context.Context, t *test) {
	code := t.run(ctx, s.d.CPU)
	t.closeAll()
	s.mu.Lock()
	s.cur = nil
	if code == codeDone {
		s.stats.Tests++
	} else {
		s.stats.Failed++
	}
	s.stats.LastEndTS, s.stats.LastCode = s.d.Clock.Wall().Unix(), code
	s.mu.Unlock()
	s.log("iperf3_test_" + code)
}

func (s *Server) count(f func(*Stats)) {
	s.mu.Lock()
	f(&s.stats)
	s.mu.Unlock()
}
