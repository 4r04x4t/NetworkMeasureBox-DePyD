//go:build !router

package rtr

import (
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed"
	"nmb/internal/speed/rtr/rmbt"
)

// The specification's constants (brief 4.2): pretest d, ping t_p, the end graces w_2 and the
// stall bound of a phase (the server's TIMEOUT 30).
const (
	pretestD   = 2 * time.Second
	pingTP     = time.Second
	graceW2    = 3 * time.Second
	stallBound = 30 * time.Second
	openBound  = 15 * time.Second
	quitBound  = time.Second
)

// test is the RMBT part of one run (brief 4.1 steps 4-10).
type test struct {
	r     *run
	p     params
	src   *rmbt.Source
	conns []*tconn
	out   testOut
	mu    sync.Mutex // guards out.serverIP and out.version while connections open
}

// tconn is one test connection.
type tconn struct {
	c    *rmbt.Conn
	dead bool
}

// testOut is what the test measured.
type testOut struct {
	reason      speed.Reason
	failed      speed.Reason // the failed phase of a partial run (D3)
	serverIP    string
	version     string
	pings       []rmbt.Ping
	pretestDown float64
	pretestUp   float64
	chunkDown   int
	chunkUp     int
	down        dirOut
	up          dirOut
}

// dirOut is one direction: its records per thread and the rate.
type dirOut struct {
	threads  int
	records  [][]rmbt.Record
	bytes    uint64
	tstar    int64
	measured bool
}

// run runs the phases; a failure of a phase before the upload ends the test without values.
func (t *test) run(ctx context.Context) testOut {
	defer t.closeAll()
	src, err := rmbt.NewSource(t.r.e.deps.Random)
	if err != nil {
		return t.failed(ctx, phaseReason("setup"))
	}
	t.src = src
	if reason := t.open(ctx, t.p.threads); reason != "" {
		return t.failed(ctx, reason)
	}
	steps := []func(context.Context) speed.Reason{t.pretestDown, t.ping, t.download}
	for _, step := range steps {
		if reason := step(ctx); reason != "" {
			return t.failed(ctx, reason)
		}
	}
	if reason := t.uploadSide(ctx); reason != "" {
		if ctx.Err() != nil {
			return t.failed(ctx, reason)
		}
		t.out.reason, t.out.failed = speed.ReasonPartial, reason
		return t.out
	}
	t.quitAll(ctx)
	return t.out
}

// uploadSide is phases 5 and 6: connections reopened where the download closed them.
func (t *test) uploadSide(ctx context.Context) speed.Reason {
	t.reopen(ctx)
	if reason := t.pretestUp(ctx); reason != "" {
		return reason
	}
	return t.upload(ctx)
}

// failed ends the test: a cancel, deadline or budget stop wins over the phase's own reason.
func (t *test) failed(ctx context.Context, reason speed.Reason) testOut {
	if ctx.Err() != nil {
		reason = t.r.ctxReason(ctx)
	}
	t.out.reason = reason
	return t.out
}

func phaseReason(phase string) speed.Reason { return ReasonPhaseFailed + speed.Reason(":"+phase) }

// open opens n connections in parallel (phase 1); at least one must stand.
func (t *test) open(ctx context.Context, n int) speed.Reason {
	conns := make([]*tconn, n)
	reasons := make([]speed.Reason, n)
	parallel(n, func(i int) { conns[i], reasons[i] = t.dial(ctx) })
	var first speed.Reason
	for i, c := range conns {
		if c != nil {
			t.conns = append(t.conns, c)
		} else if first == "" {
			first = reasons[i]
		}
	}
	if len(t.conns) == 0 {
		return first
	}
	return ""
}

// dial opens one test connection: bound dial, verified TLS with the test server's name (an IP
// literal is checked against the IP SANs), the upgrade or none by server type, the token.
func (t *test) dial(ctx context.Context) (*tconn, speed.Reason) {
	octx, cancel := t.r.req.Clock.WithTimeout(ctx, openBound)
	defer cancel()
	raw, err := t.r.dialCounted(octx, net.JoinHostPort(t.p.address, strconv.Itoa(t.p.port)))
	if err != nil {
		return nil, ReasonConnectFailed
	}
	stop := context.AfterFunc(octx, func() { _ = raw.Close() })
	tc, err := t.r.e.handshake(octx, raw, t.p.address)
	if err != nil {
		stop()
		_ = raw.Close()
		return nil, ReasonTLSFailed
	}
	c := rmbt.NewConn(tc)
	err = c.Handshake(t.p.serverType == serverTypeHTTP, t.p.address, t.r.e.deps.Version, t.p.token)
	if !stop() || err != nil {
		_ = raw.Close()
		return nil, connReason(err)
	}
	context.AfterFunc(ctx, func() { _ = c.Close() })
	t.noteServer(raw, c.Version)
	return &tconn{c: c}, ""
}

// noteServer keeps the first connection's peer address and the server's version.
func (t *test) noteServer(raw net.Conn, version string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.out.serverIP != "" {
		return
	}
	if ta, ok := raw.RemoteAddr().(*net.TCPAddr); ok {
		t.out.serverIP = ta.IP.String()
	}
	t.out.version = version
}

func connReason(err error) speed.Reason {
	switch {
	case errors.Is(err, rmbt.ErrTokenRefused):
		return ReasonTokenRefused
	case errors.Is(err, rmbt.ErrProtocol):
		return ReasonProtocol
	}
	return ReasonConnectFailed
}

// live are the connections still open.
func (t *test) live() []*tconn {
	var out []*tconn
	for _, c := range t.conns {
		if !c.dead {
			out = append(out, c)
		}
	}
	return out
}

// reopen opens again the connections the download closed (specification phase 5).
func (t *test) reopen(ctx context.Context) {
	missing := t.p.threads - len(t.live())
	if missing <= 0 {
		return
	}
	add := make([]*tconn, missing)
	parallel(missing, func(i int) { add[i], _ = t.dial(ctx) })
	for _, c := range add {
		if c != nil {
			t.conns = append(t.conns, c)
		}
	}
}

// phase runs fn on each of conns from one start (a barrier), under a deadline that closes a
// connection still busy at its end; a connection whose fn failed is closed and dropped.
func (t *test) phase(ctx context.Context, conns []*tconn, bound time.Duration, fn func(i int, c *rmbt.Conn, el rmbt.Elapsed) error) []error {
	pctx, cancel := t.r.req.Clock.WithTimeout(ctx, bound)
	defer cancel()
	errs := make([]error, len(conns))
	start := make(chan struct{})
	var t0 clock.Mono
	el := func() time.Duration { return t.r.req.Clock.Mono().Sub(t0) }
	var wg sync.WaitGroup
	for i, c := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stop := context.AfterFunc(pctx, func() { _ = c.c.Close() })
			<-start
			errs[i] = fn(i, c.c, el)
			if !stop() && errs[i] == nil {
				errs[i] = context.DeadlineExceeded
			}
		}()
	}
	t0 = t.r.req.Clock.Mono()
	close(start)
	wg.Wait()
	for i, c := range conns {
		if errs[i] != nil {
			c.dead = true
			_ = c.c.Close()
		}
	}
	return errs
}

// closeAll closes every connection.
func (t *test) closeAll() {
	for _, c := range t.conns {
		_ = c.c.Close()
	}
}

// quitAll sends QUIT on the live connections (best effort, 1 s).
func (t *test) quitAll(ctx context.Context) {
	live := t.live()
	t.phase(ctx, live, quitBound, func(_ int, c *rmbt.Conn, _ rmbt.Elapsed) error { return c.Quit() })
}

func parallel(n int, fn func(i int)) {
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(i)
		}()
	}
	wg.Wait()
}

// noCount is the payload counter of a phase: the wire bytes are counted by the socket wrapper.
func noCount(int) {}
