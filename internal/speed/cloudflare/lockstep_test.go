//go:build !router

package cloudflare

import (
	"fmt"
	"net"
	"sync"
	"syscall"
)

// lockstep ties the fake clock to the client's own progress (B4 of the verification of
// 64c8eea): every open client connection that is not exempt must move a byte between two clock
// steps, so fake time never runs ahead of a stream that is moving data, whatever the host's
// load. A connection the test stalls on purpose is exempt. While a dial waits out a fake
// connect delay (the test's own fake time), connections that are not inside a Read or Write
// (prepared ones waiting for that dial) hold nothing up.
type lockstep struct {
	mu     sync.Mutex
	open   map[*lconn]bool // -> moved since the last step
	busy   map[*lconn]int  // Reads and Writes in progress
	exempt map[string]bool // client addresses
	signal chan struct{}
	dials  int // connects in progress: no step while one runs (a real connect takes no fake time)
	slow   int // dials waiting out a fake connect delay
}

func (l *lockstep) delaying(d int) {
	l.mu.Lock()
	l.slow += d
	l.mu.Unlock()
	l.poke()
}

func (l *lockstep) dialing(d int) {
	l.mu.Lock()
	l.dials += d
	l.mu.Unlock()
	l.poke()
}

func newLockstep() *lockstep {
	return &lockstep{open: map[*lconn]bool{}, busy: map[*lconn]int{}, exempt: map[string]bool{}, signal: make(chan struct{}, 1)}
}

func (l *lockstep) poke() {
	select {
	case l.signal <- struct{}{}:
	default:
	}
}

// state describes what the lock-step waits for (for a failing test's message).
func (l *lockstep) state() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := fmt.Sprintf("dials %d;", l.dials)
	for c, m := range l.open {
		if !m && l.busy[c] > 0 && !l.exempt[c.LocalAddr().String()] {
			s += " unmoved " + c.LocalAddr().String()
		}
	}
	return s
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
		if !m && (l.slow == 0 || l.busy[c] > 0) && !l.exempt[c.LocalAddr().String()] {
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

func (c *lconn) io(d int) {
	c.l.mu.Lock()
	c.l.busy[c] += d
	if c.l.busy[c] <= 0 {
		delete(c.l.busy, c)
	}
	c.l.mu.Unlock()
	c.l.poke()
}

func (c *lconn) Read(p []byte) (int, error) {
	c.io(1)
	defer c.io(-1)
	n, err := c.TCPConn.Read(p)
	if n > 0 {
		c.mark()
	}
	return n, err
}

func (c *lconn) Write(p []byte) (int, error) {
	c.io(1)
	defer c.io(-1)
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
