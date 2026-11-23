package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall"
	"time"

	"nmb/internal/clock"
)

// Handler answers one request: its result (encoded as the answer's result; nil is {}) or an
// error (an *Error is answered as it is; any other error as internal, without its text). ctx
// ends at the verb's answer limit.
type Handler func(ctx context.Context, req *Request) (any, error)

// StreamHandler serves a stream verb: it calls s.Open with the first result, then s.Send for
// each event, until ctx ends (the client closed or was dropped) or it returns.
type StreamHandler func(ctx context.Context, req *Request, s *Stream) error

// Verb is a row of the verb table with its handler: Handle for a verb whose Spec.Stream is
// false, HandleStream for a stream verb.
type Verb struct {
	Spec
	Handle       Handler
	HandleStream StreamHandler
}

// Request is a request as a handler sees it.
type Request struct {
	ID   int64
	Verb string
	Args json.RawMessage
	Peer Peer
}

// Decode reads the args strictly into v: unknown members refused.
func (r *Request) Decode(v any) error {
	if err := decodeArgs(r.Args, v); err != nil {
		return NewError(CodeInvalid, "args do not fit the verb")
	}
	return nil
}

// Notice is a server event for the component's log: codes and the peer's uid only, never a
// frame's content.
type Notice struct {
	Event string // ipc_busy, ipc_refused, ipc_frame_refused, ipc_idle_closed, ipc_stream_dropped, ipc_answer_timeout, ipc_peer_unknown
	UID   uint32
	Verb  string
	Code  Code
}

// Config is what a server needs; every member is required except Notice.
type Config struct {
	Clock  clock.Clock
	Self   []string // the components this process hosts
	Verbs  []Verb
	Peers  Resolver
	Notice func(Notice)

	cred func(*net.UnixConn) (syscall.Ucred, error) // tests only: in place of SO_PEERCRED
}

// Server serves one component's socket.
type Server struct {
	cfg     Config
	specs   []Spec
	verbs   map[string]*Verb
	readers readerPool

	mu      sync.Mutex
	conns   map[*conn]struct{}
	perUID  map[uint32]int
	streams map[uint32]int
	closed  bool
	lns     []Acceptor
	wg      sync.WaitGroup
	ctx     context.Context // ends at Close
	stop    context.CancelFunc
}

// Acceptor is a listening socket: *Listener of Listen, or a *net.UnixListener.
type Acceptor interface {
	AcceptUnix() (*net.UnixConn, error)
	Close() error
}

// NewServer checks the table and returns a server.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Clock == nil || cfg.Peers == nil || len(cfg.Self) == 0 {
		return nil, errors.New("ipc: a server needs a Clock, a Resolver and its own components")
	}
	if cfg.cred == nil {
		cfg.cred = Credentials
	}
	s := &Server{cfg: cfg, verbs: map[string]*Verb{}, conns: map[*conn]struct{}{},
		perUID: map[uint32]int{}, streams: map[uint32]int{}}
	s.ctx, s.stop = context.WithCancel(context.Background())
	for i := range cfg.Verbs {
		v := &cfg.Verbs[i]
		hasStream, hasHandle := v.HandleStream != nil, v.Handle != nil
		if hasStream == hasHandle || v.Stream != hasStream {
			return nil, fmt.Errorf("ipc: verb %q needs exactly one handler of its kind", v.Name)
		}
		s.specs = append(s.specs, v.Spec)
		s.verbs[v.Name] = v
	}
	if err := ValidateSpecs(s.specs); err != nil {
		return nil, fmt.Errorf("ipc: %w", err)
	}
	return s, nil
}

// Serve accepts connections until the listener is closed or the server is closed. The server
// closes the listener at Close; a listener given to a server that is closed already is closed
// at once (else its queued clients would wait for an accept that never comes).
func (s *Server) Serve(ln Acceptor) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = ln.Close()
		return net.ErrClosed
	}
	s.lns = append(s.lns, ln)
	s.mu.Unlock()
	pause := acceptPauseMin
	for {
		c, err := ln.AcceptUnix()
		switch {
		case err == nil:
			pause = acceptPauseMin
			s.accept(c)
		case s.isClosed() || errors.Is(err, net.ErrClosed):
			return net.ErrClosed
		default:
			// A failed accept (no descriptor left, EMFILE) must not end the socket for good:
			// pause on the component's clock, longer each time up to 1 s, and go on.
			s.notice(Notice{Event: "ipc_accept_failed", Code: CodeUnavailable})
			if s.cfg.Clock.Sleep(s.ctx, pause) != nil {
				return net.ErrClosed
			}
			pause = min(2*pause, acceptPauseMax)
		}
	}
}

// The pauses after a failed accept.
const (
	acceptPauseMin = 5 * time.Millisecond
	acceptPauseMax = time.Second
)

func (s *Server) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Server) notice(n Notice) {
	if s.cfg.Notice != nil {
		s.cfg.Notice(n)
	}
}

// accept identifies the peer and admits the connection, or answers busy and closes it.
func (s *Server) accept(uc *net.UnixConn) {
	cred, err := s.cfg.cred(uc)
	if err != nil {
		_ = uc.Close()
		return
	}
	comps, err := s.cfg.Peers.ComponentOf(cred.Uid)
	if err != nil {
		comps = nil
		s.notice(Notice{Event: "ipc_peer_unknown", UID: cred.Uid})
	}
	peer := Peer{UID: cred.Uid, PID: cred.Pid, Components: comps}
	c := newConn(s, uc, peer, readLimit(s.specs, comps, s.cfg.Self))
	switch s.admit(c) {
	case admitted:
		go func() {
			defer s.wg.Done()
			defer s.release(c) // after serve, which waits for its handler: the place is held until then
			c.serve()
		}()
	case overCap:
		s.notice(Notice{Event: "ipc_busy", UID: cred.Uid, Code: CodeBusy})
		go func() {
			defer s.wg.Done()
			c.refuseBusy()
		}()
	default:
		_ = uc.Close()
	}
}

// admission is admit's answer.
type admission int

const (
	admitted admission = iota
	overCap
	serverClosed
)

// admit applies the connection caps (O-F04-352). It counts the connection's goroutine in wg under
// the lock Close takes to set closed, so that no goroutine is added once Close waits.
func (s *Server) admit(c *conn) admission {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return serverClosed
	}
	s.wg.Add(1)
	if len(s.conns) >= MaxConns || s.perUID[c.peer.UID] >= MaxConnsPerUID {
		return overCap
	}
	s.conns[c] = struct{}{}
	s.perUID[c.peer.UID]++
	return admitted
}

func (s *Server) release(c *conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.conns, c)
	if s.perUID[c.peer.UID]--; s.perUID[c.peer.UID] <= 0 {
		delete(s.perUID, c.peer.UID)
	}
}

// openStream applies the stream cap per uid.
func (s *Server) openStream(uid uint32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streams[uid] >= MaxStreamsPerUID {
		return false
	}
	s.streams[uid]++
	return true
}

func (s *Server) closeStream(uid uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streams[uid]--; s.streams[uid] <= 0 {
		delete(s.streams, uid)
	}
}

// Close stops accepting, closes every connection and waits for every goroutine the server
// started: the connections', their handlers' and their streams'. A handler gets its ctx ended; one
// that ignores it keeps Close waiting until it returns.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.stop()
	lns := s.lns
	var conns []*conn
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, ln := range lns {
		_ = ln.Close()
	}
	for _, c := range conns {
		c.close()
	}
	s.wg.Wait()
	return nil
}
