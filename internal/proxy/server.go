//go:build !router

package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Limits (brief N-11p 3).
const (
	MaxConns     = 64
	MaxPerClient = 8
	HeadTimeout  = 10 * time.Second
	DialTimeout  = 10 * time.Second
	IdleTimeout  = 5 * time.Minute
	DefaultPort  = 8443
)

// DefaultPorts are the targets allowed unless the owner adds more.
var DefaultPorts = []uint16{443}

// Counters are the status numbers (no target, no client address).
type Counters struct {
	Active     int64  `json:"active"`
	Total      uint64 `json:"total"`
	Refused    uint64 `json:"refused"`
	AuthFailed uint64 `json:"auth_failed"`
	Locked     uint64 `json:"locked"`
	BytesUp    uint64 `json:"bytes_up"`
	BytesDown  uint64 `json:"bytes_down"`
}

// Server is the CONNECT proxy over one or more listeners.
type Server struct {
	Creds   func() Credentials
	Ports   func() []uint16
	Own     func() []netip.Addr
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	Dial    DialFunc
	Now     func() time.Time
	After   func(time.Duration) <-chan time.Time
	Logf    func(code string) // codes and counts only: never a target, never a credential
	// Allow is the target policy; nil is Allowed (tests add the test bed's "internet").
	Allow func(a netip.Addr, own []netip.Addr) bool

	// Random fills the cache key (crypto/rand); nil leaves it zero.
	Random                                       func([]byte) error
	auth                                         checker
	lock                                         lockout
	mu                                           sync.Mutex
	per                                          map[netip.Addr]int
	active                                       atomic.Int64
	total, refused, authFailed, locked, up, down atomic.Uint64
}

// Stats gives the counters.
func (s *Server) Stats() Counters {
	return Counters{Active: s.active.Load(), Total: s.total.Load(), Refused: s.refused.Load(), AuthFailed: s.authFailed.Load(),
		Locked: s.locked.Load(), BytesUp: s.up.Load(), BytesDown: s.down.Load()}
}

func (s *Server) log(code string) {
	if s.Logf != nil {
		s.Logf(code)
	}
}

// Serve accepts on ln until ctx ends or ln is closed.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		go s.handle(ctx, c)
	}
}

func (s *Server) acquire(a netip.Addr) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.per == nil {
		s.per = map[netip.Addr]int{}
	}
	if s.active.Load() >= MaxConns || s.per[a] >= MaxPerClient {
		return false
	}
	s.per[a]++
	s.active.Add(1)
	return true
}

func (s *Server) release(a netip.Addr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.per[a]--; s.per[a] <= 0 {
		delete(s.per, a)
	}
	s.active.Add(-1)
}

func reply(c net.Conn, status string, extra string) {
	_, _ = io.WriteString(c, "HTTP/1.1 "+status+"\r\n"+extra+"Content-Length: 0\r\nConnection: close\r\n\r\n")
}

const challenge = "Proxy-Authenticate: Basic realm=\"NetworkMeasureBox\"\r\n"

func peerAddr(c net.Conn) netip.Addr {
	if ap, err := netip.ParseAddrPort(c.RemoteAddr().String()); err == nil {
		return ap.Addr().Unmap()
	}
	return netip.Addr{}
}

func (s *Server) handle(ctx context.Context, c net.Conn) {
	defer func() { _ = c.Close() }()
	peer := peerAddr(c)
	if !s.acquire(peer) {
		s.refused.Add(1)
		reply(c, "503 Service Unavailable", "")
		return
	}
	defer s.release(peer)
	s.total.Add(1)
	_ = c.SetDeadline(s.Now().Add(HeadTimeout))
	br := bufio.NewReaderSize(c, 1024)
	r, ok := s.readRequest(c, br)
	if !ok || !s.admit(c, peer, r) {
		return
	}
	up, status := s.connect(ctx, r)
	if up == nil {
		s.refused.Add(1)
		reply(c, status, "")
		return
	}
	defer func() { _ = up.Close() }()
	_ = c.SetDeadline(time.Time{})
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	s.splice(c, br, up)
}

// readRequest reads and parses the CONNECT head; on failure it has already answered the client.
func (s *Server) readRequest(c net.Conn, br *bufio.Reader) (Request, bool) {
	head, err := ReadHead(br)
	if err != nil {
		s.refused.Add(1)
		if errors.Is(err, ErrTooLarge) {
			reply(c, "431 Request Header Fields Too Large", "")
		}
		return Request{}, false
	}
	r, err := ParseHead(head)
	switch {
	case errors.Is(err, ErrMethod):
		s.refused.Add(1)
		reply(c, "405 Method Not Allowed", "Allow: CONNECT\r\n")
		return Request{}, false
	case err != nil:
		s.refused.Add(1)
		reply(c, "400 Bad Request", "")
		return Request{}, false
	}
	return r, true
}

// admit applies the lockout, the credentials and the port list; on refusal it has already
// answered the client.
func (s *Server) admit(c net.Conn, peer netip.Addr, r Request) bool {
	if s.lock.locked(peer, s.Now()) {
		s.locked.Add(1)
		reply(c, "407 Proxy Authentication Required", challenge)
		return false
	}
	if !r.Auth || !s.auth.check(s.Creds(), r.User, r.Pass, s.Random) {
		s.authFailed.Add(1)
		s.lock.fail(peer, s.Now())
		s.log("proxy_auth_failed")
		reply(c, "407 Proxy Authentication Required", challenge)
		return false
	}
	s.lock.ok(peer)
	if !slices.Contains(s.Ports(), r.Port) {
		s.refused.Add(1)
		reply(c, "403 Forbidden", "")
		return false
	}
	return true
}

// connect resolves (a literal is taken as it is), applies the policy to every address and dials
// the survivors only: a name is never resolved twice (no rebinding between check and dial).
func (s *Server) connect(ctx context.Context, r Request) (net.Conn, string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-s.After(DialTimeout):
			cancel()
		case <-ctx.Done():
		}
	}()
	var cands []netip.Addr
	if a, err := netip.ParseAddr(r.Host); err == nil {
		cands = []netip.Addr{a}
	} else {
		as, err := s.Resolve(ctx, r.Host)
		if err != nil {
			return nil, "502 Bad Gateway"
		}
		cands = as
	}
	var own []netip.Addr
	if s.Own != nil {
		own = s.Own()
	}
	allow := s.Allow
	if allow == nil {
		allow = Allowed
	}
	var ok []netip.Addr
	for _, a := range cands {
		if allow(a, own) {
			ok = append(ok, a.Unmap())
		}
	}
	if len(ok) == 0 {
		return nil, "403 Forbidden"
	}
	up, err := happy(ctx, s.Dial, ok, r.Port, s.After)
	if err != nil {
		return nil, "502 Bad Gateway"
	}
	return up, ""
}

// idle is a connection whose every read and write pushes the idle deadline.
type idle struct {
	net.Conn
	now func() time.Time
}

func (c idle) Read(p []byte) (int, error) {
	_ = c.SetDeadline(c.now().Add(IdleTimeout))
	return c.Conn.Read(p)
}

func (s *Server) splice(client net.Conn, br *bufio.Reader, up net.Conn) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		n, _ := io.Copy(up, io.MultiReader(io.LimitReader(br, int64(br.Buffered())), idle{client, s.Now}))
		s.up.Add(uint64(n)) // #nosec G115 -- io.Copy counts are not negative
		closeWrite(up)
	}()
	n, _ := io.Copy(client, idle{up, s.Now})
	s.down.Add(uint64(n)) // #nosec G115 -- io.Copy counts are not negative
	closeWrite(client)
	wg.Wait()
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	} else {
		_ = c.Close()
	}
}
