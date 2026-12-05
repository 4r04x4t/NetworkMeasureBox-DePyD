package client

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/proto"
)

// session is the state of one run.
type session struct {
	cfg    Config
	deps   Deps
	clk    clock.Clock
	cookie proto.Cookie

	mu      sync.Mutex
	ctrl    net.Conn
	ctrlRTT time.Duration // the control connection's RTT before data flowed (readCtrlRTT)
	streams []*stream
	closed  bool

	phase     string
	total     atomic.Uint64 // payload of both directions, for the budget
	stopping  atomic.Bool   // the running window has ended: senders stop
	sent      atomic.Uint64 // payload written, for the Meter
	recv      atomic.Uint64 // payload read, for the Meter
	meterMu   sync.Mutex    // orders the Meter stores: the last one holds the newest counts
	overrun   atomic.Bool   // the budget was crossed after the window: kept, flagged
	stopped   atomic.Bool   // the budget was crossed inside the window: the run is stopped
	cancel    context.CancelCauseFunc
	workers   sync.WaitGroup
	receivers sync.WaitGroup // the receiving streams, for the drain after the end
}

func newSession(cfg Config, deps Deps, cookie proto.Cookie) *session {
	if deps.TCPInfo == nil {
		deps.TCPInfo = readTCPInfo
	}
	if deps.SockBuf == nil {
		deps.SockBuf = sockRecvBuf
	}
	return &session{cfg: cfg, deps: deps, clk: deps.Clock, cookie: cookie, phase: PhaseConnect}
}

// run is the state machine of brief M-09 3.1: connect, cookie, parameters, streams, running,
// results, end. Every connection is closed before it returns and every goroutine has ended.
func (s *session) run(parent context.Context) (Measurement, error) {
	runCtx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	s.cancel = cancel
	ctx, stopRun := s.clk.WithTimeout(runCtx, s.cfg.Duration+RunSlack)
	defer stopRun()
	abort := context.AfterFunc(ctx, s.abort)
	m, err := s.steps(ctx)
	if stopped := abort(); err != nil && (!stopped || ctx.Err() != nil) {
		s.abort() // ended by its context: CLIENT_TERMINATE even when the step saw it first
	}
	s.closeConns()
	s.workers.Wait()
	m.Sent, m.Received, m.PerStream = s.counts()
	m.BudgetAfterWindow = s.overrun.Load()
	if err != nil {
		return m, s.failure(ctx, parent, runCtx, err)
	}
	return m, nil
}

func (s *session) steps(ctx context.Context) (Measurement, error) {
	m := Measurement{Reverse: s.cfg.Reverse, Streams: s.cfg.Streams}
	if err := s.connect(ctx, &m); err != nil {
		return m, err
	}
	if err := s.exchangeParams(ctx); err != nil {
		return m, err
	}
	if err := s.openStreams(ctx); err != nil {
		return m, err
	}
	msgs, err := s.runTest(ctx, &m)
	if err != nil {
		return m, err
	}
	if err := s.exchangeResults(ctx, msgs, &m); err != nil {
		return m, err
	}
	return m, s.finish(ctx)
}

// connect opens the control connection within ConnectTimeout and sends the cookie.
func (s *session) connect(ctx context.Context, m *Measurement) error {
	dctx, cancel := s.clk.WithTimeout(ctx, ConnectTimeout)
	defer cancel()
	c, err := s.deps.Dial(dctx, "tcp", s.cfg.Address)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &Failure{Reason: dialReason(err), Phase: PhaseConnect, Err: err}
	}
	if !s.setCtrl(c) {
		return context.Canceled
	}
	setNoDelay(c)
	m.Remote, m.Local = addrPort(c.RemoteAddr()), addrPort(c.LocalAddr())
	s.phase = PhaseCookie
	return s.guard(ctx, func(context.Context) error {
		if _, err := c.Write(s.cookie[:]); err != nil {
			return err
		}
		if err := s.expect(proto.ParamExchange); err != nil {
			return err
		}
		s.readCtrlRTT()
		return nil
	})
}

// exchangeParams sends the parameter frame and waits for CREATE_STREAMS.
func (s *session) exchangeParams(ctx context.Context) error {
	p := proto.Params{TCP: true, Time: int(s.cfg.Duration / time.Second), Parallel: s.cfg.Streams,
		Reverse: s.cfg.Reverse, Len: s.cfg.BlockSize, ClientVersion: s.cfg.ClientVersion}
	body, err := p.Encode()
	if err != nil {
		return &Failure{Reason: speed.ReasonPlanRefused, Phase: PhaseCookie, Err: err}
	}
	return s.guard(ctx, func(context.Context) error {
		if err := proto.WriteFrame(s.ctrl, body); err != nil {
			return err
		}
		s.phase = PhaseAfterParams
		return s.expect(proto.CreateStreams)
	})
}

// openStreams connects the data streams one after the other, each with the cookie (the server
// numbers them in that order), then waits for TEST_START and TEST_RUNNING.
func (s *session) openStreams(ctx context.Context) error {
	s.phase = PhaseStreams
	for range s.cfg.Streams {
		if err := s.openStream(ctx); err != nil {
			return err
		}
	}
	return s.guard(ctx, func(context.Context) error {
		if err := s.expect(proto.TestStart); err != nil {
			return err
		}
		return s.expect(proto.TestRunning)
	})
}

func (s *session) openStream(ctx context.Context) error {
	dctx, cancel := s.clk.WithTimeout(ctx, ConnectTimeout)
	defer cancel()
	c, err := s.deps.Dial(dctx, "tcp", s.cfg.Address)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &Failure{Reason: speed.ReasonStreamFailed, Phase: PhaseStreams, Err: err}
	}
	st, err := newStream(s, c)
	if err != nil {
		_ = c.Close()
		return &Failure{Reason: speed.ReasonStreamFailed, Phase: PhaseStreams, Err: err}
	}
	if !s.addStream(st) {
		return context.Canceled
	}
	if !s.sizeRecvBuffer(st) {
		return &Failure{Reason: speed.ReasonStreamFailed, Phase: PhaseStreams, Err: errors.New("SO_RCVBUF refused")}
	}
	return s.guard(ctx, func(context.Context) error {
		_, err := c.Write(s.cookie[:])
		return err
	})
}

// guard runs fn with a PhaseWait deadline: when it passes, every connection is closed, so fn's
// blocked read or write ends, and the run ends as a timeout. fn gets the phase's context for
// any receive it makes, which must select on it.
func (s *session) guard(ctx context.Context, fn func(pctx context.Context) error) error {
	pctx, cancel := s.clk.WithTimeout(ctx, PhaseWait)
	defer cancel()
	stop := context.AfterFunc(pctx, func() {
		if ctx.Err() != nil {
			s.abort() // the run itself ended: tell the server
			return
		}
		s.closeConns()
	})
	err := fn(pctx)
	if !stop() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &Failure{Reason: speed.ReasonTimeout, Phase: s.phase, Err: errors.New("no answer within the phase deadline")}
	}
	return err
}

// expect reads one message from the control connection and checks that it is want.
func (s *session) expect(want proto.State) error {
	m, err := readMessage(s.ctrl)
	if err != nil {
		return s.readFailure(err)
	}
	return s.check(m, want)
}

// abort ends a run whose context ended: CLIENT_TERMINATE to the server, then every connection
// closed (brief M-09 3.2 "Cancel"). The byte is written under the lock, so no other close can
// come between (a phase deadline of the same context calls abort too).
func (s *session) abort() {
	s.mu.Lock()
	if s.ctrl != nil && !s.closed {
		_ = proto.WriteState(s.ctrl, proto.ClientTerminate)
	}
	s.mu.Unlock()
	s.closeConns()
}

func (s *session) setCtrl(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		_ = c.Close()
		return false
	}
	s.ctrl = c
	return true
}

func (s *session) addStream(st *stream) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		_ = st.conn.Close()
		return false
	}
	s.streams = append(s.streams, st)
	return true
}

// closeConns closes the control connection and every stream, once.
func (s *session) closeConns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	if s.ctrl != nil {
		_ = s.ctrl.Close()
	}
	for _, st := range s.streams {
		_ = st.conn.Close()
	}
}

func (s *session) snapshot() []*stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*stream(nil), s.streams...)
}

func (s *session) counts() (sent, recv uint64, per []uint64) {
	for _, st := range s.snapshot() {
		n := st.bytes.Load()
		per = append(per, n)
		if st.sender {
			sent += n
		} else {
			recv += n
		}
	}
	return sent, recv, per
}

// account adds payload bytes of one direction, stores the live figure and, inside the window,
// stops the run when the budget is reached. Bytes after the window (in flight at TEST_END) still
// count; crossing the budget with them only flags the measurement.
func (s *session) account(n int, sender bool) {
	if n <= 0 {
		return
	}
	if sender {
		s.sent.Add(uint64(n)) // #nosec G115 -- n is positive
	} else {
		s.recv.Add(uint64(n)) // #nosec G115 -- n is positive
	}
	if s.deps.Meter != nil {
		// Load and store under one lock: unlocked, a stream preempted between its loads and its
		// store could overwrite another stream's newer figure, and the Meter stayed below what
		// was read once the streams were idle (gate INT-2b, a runner waiting on it hung).
		s.meterMu.Lock()
		s.deps.Meter.Store(speed.Usage{BytesDown: s.recv.Load(), BytesUp: s.sent.Load()})
		s.meterMu.Unlock()
	}
	t := s.total.Add(uint64(n)) // #nosec G115 -- n is positive
	if s.cfg.MaxBytes == 0 || t < s.cfg.MaxBytes {
		return
	}
	// stopping is read before stopped: a stop inside the window stores stopped before the
	// cancel that ends the window and sets stopping, so a stream that sees stopping also sees
	// that stop. Read the other way round, a stream preempted between the two reads while
	// another stream stopped the run flagged a stop inside the window as after it (gate
	// main+int/2, mips and armv7 under QEMU).
	if s.stopping.Load() {
		if !s.stopped.Load() {
			s.overrun.Store(true) // after the window: the measurement stands (decision N-2 of round 3)
		}
		return
	}
	if s.stopped.CompareAndSwap(false, true) {
		s.cancel(errBudget)
	}
}

// failure turns an error of a step into a *Failure: a done context is the budget, the person's
// cancel or the whole-run deadline, whatever the step itself saw.
func (s *session) failure(ctx, parent, runCtx context.Context, err error) error {
	switch {
	case errors.Is(context.Cause(runCtx), errBudget):
		return &Failure{Reason: speed.ReasonDataBudget, Phase: s.phase, Err: errBudget}
	case parent.Err() != nil:
		return &Failure{Reason: speed.ReasonCancelled, Phase: s.phase, Err: context.Cause(parent)}
	case ctx.Err() != nil:
		return &Failure{Reason: speed.ReasonTimeout, Phase: s.phase, Err: errors.New("whole-run deadline passed")}
	}
	var f *Failure
	if errors.As(err, &f) {
		return f
	}
	return &Failure{Reason: speed.ReasonProtocolError, Phase: s.phase, Err: err}
}

func addrPort(a net.Addr) netip.AddrPort {
	if ta, ok := a.(*net.TCPAddr); ok {
		return ta.AddrPort()
	}
	ap, _ := netip.ParseAddrPort(a.String())
	return ap
}

func setNoDelay(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
}

// dialReason classifies a failed connect by the error's kind, never by its text (fault N2).
func dialReason(err error) speed.Reason {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return speed.ReasonDNSFailed
	}
	return speed.ReasonServerUnreachable
}
