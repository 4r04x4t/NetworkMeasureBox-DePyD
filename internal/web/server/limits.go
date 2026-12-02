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
// MaxConnsPerAddr from one client address. A connection over a limit gets one fixed 503
// "overloaded" answer and is closed; the answer is written by a bounded number of helpers
// under a timer, so refusing never waits for a slow client and never holds the accept loop.

const (
	// MaxConns and MaxConnsPerAddr are the limits of F-04e 4.2.
	MaxConns        = 64
	MaxConnsPerAddr = 16
	refuseWriters   = 8
	refuseTimeout   = 2 * time.Second
	// NoticeOverloaded counts a connection turned away; NoticePanic a handler that panicked.
	NoticeOverloaded = "web_overloaded"
	NoticePanic      = "web_panic"
)

type limitListener struct {
	net.Listener
	clk    clock.Clock
	plain  bool // the 503 can be written as text (no TLS on this listener)
	notice func(string)
	slots  chan struct{} // the helpers that write a refusal
	mu     sync.Mutex
	total  int
	per    map[netip.Addr]int
}

func newLimitListener(ln net.Listener, clk clock.Clock, plain bool, notice func(string)) *limitListener {
	return &limitListener{Listener: ln, clk: clk, plain: plain, notice: notice,
		slots: make(chan struct{}, refuseWriters), per: map[netip.Addr]int{}}
}

// Accept returns the next connection that is within the limits.
func (l *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		addr := connAddr(c.RemoteAddr())
		if l.take(addr) {
			return &countedConn{Conn: c, release: func() { l.release(addr) }}, nil
		}
		l.notice(NoticeOverloaded)
		l.refuse(c)
	}
}

func (l *limitListener) take(addr netip.Addr) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= MaxConns || l.per[addr] >= MaxConnsPerAddr {
		return false
	}
	l.total++
	l.per[addr]++
	return true
}

func (l *limitListener) release(addr netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if l.per[addr]--; l.per[addr] <= 0 {
		delete(l.per, addr)
	}
}

func (l *limitListener) open() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total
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

// connAddr is the address of a connection's end without its port and zone, an IPv4-mapped
// address as IPv4; the zero address when it cannot be read.
func connAddr(a net.Addr) netip.Addr {
	if a == nil {
		return netip.Addr{}
	}
	if tcp, ok := a.(*net.TCPAddr); ok {
		return tcp.AddrPort().Addr().Unmap().WithZone("")
	}
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap().WithZone("")
}
