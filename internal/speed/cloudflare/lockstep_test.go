//go:build !router

package cloudflare

import (
	"net"
	"sync"
	"syscall"
)

// lockstep ties the fake clock to the client's own progress (B4 of the verification of
// 64c8eea): every open client connection that is not exempt must read or write a byte between
// two clock steps, so fake time never runs ahead of a stream that is moving data, whatever the
// host's load. A connection the test stalls on purpose is exempt.
type lockstep struct {
	mu     sync.Mutex
	open   map[*lconn]bool // -> moved since the last step
	exempt map[string]bool // client addresses
	signal chan struct{}
	dials  int // connects in progress: no step while one runs (a real connect takes no fake time)
}

func (l *lockstep) dialing(d int) {
	l.mu.Lock()
	l.dials += d
	l.mu.Unlock()
	l.poke()
}

func newLockstep() *lockstep {
	return &lockstep{open: map[*lconn]bool{}, exempt: map[string]bool{}, signal: make(chan struct{}, 1)}
}

func (l *lockstep) poke() {
	select {
	case l.signal <- struct{}{}:
	default:
	}
}

func (l *lockstep) exemptAddr(a string) {
	l.mu.Lock()
	l.exempt[a] = true
	l.mu.Unlock()
	l.poke()
}

// allMoved says every open, non-exempt connection moved since the last step, and starts the
// next step.
func (l *lockstep) allMoved() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dials > 0 {
		return false
	}
	for c, m := range l.open {
		if !m && !l.exempt[c.LocalAddr().String()] {
			return false
		}
	}
	for c := range l.open {
		l.open[c] = false
	}
	return true
}

// lconn is a client connection under the lock-step; TCP_INFO stays readable (SyscallConn).
type lconn struct {
	*net.TCPConn
	l *lockstep
}

func (l *lockstep) wrap(c *net.TCPConn) *lconn {
	lc := &lconn{TCPConn: c, l: l}
	l.mu.Lock()
	l.open[lc] = false
	l.mu.Unlock()
	return lc
}

func (c *lconn) mark() {
	c.l.mu.Lock()
	if _, ok := c.l.open[c]; ok {
		c.l.open[c] = true
	}
	c.l.mu.Unlock()
	c.l.poke()
}

func (c *lconn) Read(p []byte) (int, error) {
	n, err := c.TCPConn.Read(p)
	if n > 0 {
		c.mark()
	}
	return n, err
}

func (c *lconn) Write(p []byte) (int, error) {
	n, err := c.TCPConn.Write(p)
	if n > 0 {
		c.mark()
	}
	return n, err
}

func (c *lconn) Close() error {
	c.l.mu.Lock()
	delete(c.l.open, c)
	c.l.mu.Unlock()
	c.l.poke()
	return c.TCPConn.Close()
}

func (c *lconn) SyscallConn() (syscall.RawConn, error) { return c.TCPConn.SyscallConn() }
