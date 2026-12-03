//go:build !router

package server

import (
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"nmb/internal/clock"
)

// Connection limits (F-04e 4.2; KF-0273, KF-0278): at most MaxConns open connections and
// MaxConnsPerAddr from one client address. A connection that arrives on a network that is
// not trusted (Config.Trust of its local address, decided in Accept before any slot is taken)
// counts in its own, smaller pool: MaxUntrustedConns in all and MaxUntrustedPerAddr from one
// address, an IPv6 address counted by its /64. Peers that only ever get 403 (or the first
// start) can therefore never take the trusted owner's places. A connection over a limit gets one fixed 503
// "overloaded" answer and is closed; the answer is written by a bounded number of helpers
// under a timer, so refusing never waits for a slow client and never holds the accept loop.

const (
	// MaxConns and MaxConnsPerAddr are the limits of F-04e 4.2.
	MaxConns        = 64
	MaxConnsPerAddr = 16
	// MaxUntrustedConns and MaxUntrustedPerAddr are the separate pool of connections from a
	// network that is not trusted.
	MaxUntrustedConns   = 16
	MaxUntrustedPerAddr = 4
	// MaxStreamsPerConn bounds the requests one HTTP/2 connection carries at once, so the
	// connection limits above still bound the requests in flight (KF-0273/KF-0278).
	MaxStreamsPerConn = 4
	untrustedV6Prefix = 64
	refuseWriters     = 8
	refuseTimeout     = 2 * time.Second
	// NoticeOverloaded counts a connection turned away; NoticePanic a handler that panicked.
	NoticeOverloaded = "web_overloaded"
	NoticePanic      = "web_panic"
)

type limitListener struct {
	net.Listener
	clk    clock.Clock
	plain  bool // the 503 can be written as text (no TLS on this listener)
	notice func(string)
	trust  func(local netip.AddrPort) Network
	slots  chan struct{} // the helpers that write a refusal
	mu     sync.Mutex
	pools  [2]connPool // [0] trusted, [1] not trusted
}

// connPool counts the open connections of one pool.
type connPool struct {
	max, maxPer int
	total       int
	per         map[netip.Addr]int
}

func newLimitListener(ln net.Listener, clk clock.Clock, plain bool, notice func(string),
	trust func(local netip.AddrPort) Network) *limitListener {
	return &limitListener{Listener: ln, clk: clk, plain: plain, notice: notice, trust: trust,
		slots: make(chan struct{}, refuseWriters), pools: newPools()}
}

// poolOf picks the pool and the counted address of a connection. The trust decision is the
// same one network() makes per request; without both addresses it is untrusted (fail closed).
func (l *limitListener) poolOf(c net.Conn) (int, netip.Addr) {
	return poolKey(addrPortOf(c.RemoteAddr()), addrPortOf(c.LocalAddr()), l.trust)
}

// poolKey is the pool (0 trusted, 1 not trusted) and the counted address of a peer.
func poolKey(peer, local netip.AddrPort, trust func(netip.AddrPort) Network) (int, netip.Addr) {
	addr := peer.Addr().WithZone("")
	if peer.IsValid() && local.IsValid() && trust(local) == NetTrusted {
		return 0, addr
	}
	if addr.Is6() {
		if p, err := addr.Prefix(untrustedV6Prefix); err == nil {
			addr = p.Addr()
		}
	}
	return 1, addr
}

// Accept returns the next connection that is within the limits.
func (l *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		pool, addr := l.poolOf(c)
		if l.take(pool, addr) {
			return &countedConn{Conn: c, release: func() { l.release(pool, addr) }}, nil
		}
		l.notice(NoticeOverloaded)
		l.refuse(c)
	}
}

func (l *limitListener) take(pool int, addr netip.Addr) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pools[pool].take(addr)
}

func (l *limitListener) release(pool int, addr netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pools[pool].release(addr)
}

func newPools() [2]connPool {
	return [2]connPool{
		{max: MaxConns, maxPer: MaxConnsPerAddr, per: map[netip.Addr]int{}},
		{max: MaxUntrustedConns, maxPer: MaxUntrustedPerAddr, per: map[netip.Addr]int{}},
	}
}

func (p *connPool) take(addr netip.Addr) bool {
	if p.total >= p.max || p.per[addr] >= p.maxPer {
		return false
	}
	p.total++
	p.per[addr]++
	return true
}

func (p *connPool) release(addr netip.Addr) {
	p.total--
	if p.per[addr]--; p.per[addr] <= 0 {
		delete(p.per, addr)
	}
}

// bodyGate bounds the request bodies being read at once by the same limits as the
// connections (F-04e 4.2; KF-0273/KF-0278). Over HTTP/1.1 a connection reads one body at a
// time, so the gate never refuses there; over HTTP/2 one connection carries up to
// MaxStreamsPerConn streams, and without the gate 16 connections from one address would read
// 64 bodies at once. A body over the gate gets 503 "overloaded".
type bodyGate struct {
	mu    sync.Mutex
	trust func(local netip.AddrPort) Network
	pools [2]connPool
}

func newBodyGate(trust func(local netip.AddrPort) Network) *bodyGate {
	return &bodyGate{trust: trust, pools: newPools()}
}

// enter takes a place for one body; the returned func gives it back, nil when there is none.
func (g *bodyGate) enter(peer, local netip.AddrPort) func() {
	pool, addr := poolKey(peer, local, g.trust)
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.pools[pool].take(addr) {
		return nil
	}
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.pools[pool].release(addr)
	}
}

func (l *limitListener) open() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pools[0].total + l.pools[1].total
}

// refuse answers 503 and closes; without a free helper, or under TLS, it only closes.
func (l *limitListener) refuse(c net.Conn) {
	if !l.plain {
		_ = c.Close()
		return
	}
	select {
	case l.slots <- struct{}{}:
	default:
		_ = c.Close()
		return
	}
	go func() {
		defer func() { <-l.slots }()
		stop := l.clk.AfterFunc(refuseTimeout, func() { _ = c.Close() })
		_, _ = c.Write(overloadedAnswer())
		stop()
		_ = c.Close()
	}()
}

// overloadedAnswer is the whole fixed answer of a connection over a limit.
func overloadedAnswer() []byte {
	body := errorBody(errCode(CodeOverloaded, "too many open connections"))
	head := "HTTP/1.1 503 Service Unavailable\r\nContent-Type: " + typeJSON + "\r\nCache-Control: " + cacheNever +
		"\r\nRetry-After: 1\r\nConnection: close\r\nX-Content-Type-Options: nosniff\r\nContent-Length: " +
		strconv.Itoa(len(body)) + "\r\n\r\n"
	return append([]byte(head), body...)
}

// countedConn gives its slot back once, when it is closed.
type countedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *countedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

// addrPortOf is a connection end's address and port, an IPv4-mapped address as IPv4; the
// zero value when it cannot be read.
func addrPortOf(a net.Addr) netip.AddrPort {
	if a == nil {
		return netip.AddrPort{}
	}
	if tcp, ok := a.(*net.TCPAddr); ok {
		ap := tcp.AddrPort()
		return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	}
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}
