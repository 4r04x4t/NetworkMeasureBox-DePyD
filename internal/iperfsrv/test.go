//go:build !router

package iperfsrv

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed/iperf3/proto"
)

// Bounds of the phases of one test.
const (
	ctrlBound    = 10 * time.Second // each control step outside the running phase
	streamsBound = 10 * time.Second // all streams connected
	runGrace     = 10 * time.Second // after time + omit, TEST_END must have come
	clientResMax = 64 << 10         // the client's result object (read and dropped)
	ioBlock      = 128 << 10        // the buffer of each stream
)

// Codes of a test's end (logged, and the status's last_code).
const (
	codeDone      = "done"
	codeParams    = "refused_params"
	codeStreams   = "streams_missing"
	codeExpired   = "time_expired"
	codeClosed    = "control_closed"
	codeProtocol  = "protocol_error"
	codeCancelled = "cancelled"
)

// test is one test: its control connection and its streams.
type test struct {
	clk    clock.Clock
	ctrl   net.Conn
	cookie proto.Cookie
	peer   netip.Addr

	mu      sync.Mutex
	want    int // streams the plan asks (0 until the parameters are read)
	streams []*stream
	full    chan struct{} // closed when the last stream is in
}

func newTest(clk clock.Clock, c net.Conn, ck proto.Cookie, peer netip.Addr) *test {
	return &test{clk: clk, ctrl: c, cookie: ck, peer: peer, full: make(chan struct{})}
}

// addStream takes a data connection while streams are expected.
func (t *test) addStream(c net.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.want == 0 || len(t.streams) >= t.want {
		return false
	}
	t.streams = append(t.streams, &stream{c: c, id: proto.StreamIDs(t.want)[len(t.streams)]})
	if len(t.streams) == t.want {
		close(t.full)
	}
	return true
}

func (t *test) closeAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.streams {
		_ = s.c.Close()
	}
	_ = t.ctrl.Close()
}

func (t *test) deadline(d time.Duration) { _ = t.ctrl.SetDeadline(t.clk.Wall().Add(d)) }

// run is the server's side of the control protocol (upstream iperf_server_api.c): parameters,
// streams, the running phase until TEST_END, the results both ways, IPERF_DONE.
func (t *test) run(ctx context.Context, cpu func() (time.Duration, time.Duration)) string {
	stop := context.AfterFunc(ctx, func() { t.deadline(0) })
	defer stop()
	p, code := t.params()
	if code != "" {
		return code
	}
	if code := t.connect(ctx, p); code != "" {
		return code
	}
	m := startMeter(t.clk, time.Duration(p.Omit)*time.Second, cpu)
	mv := t.move(p)
	code = t.awaitEnd(p)
	sum := mv.stop(m)
	if code != "" {
		return ended(ctx, code)
	}
	return ended(ctx, t.results(p, sum))
}

func ended(ctx context.Context, code string) string {
	if ctx.Err() != nil {
		return codeCancelled
	}
	return code
}

// params sends PARAM_EXCHANGE and checks the client's parameters.
func (t *test) params() (Plan, string) {
	t.deadline(ctrlBound)
	if proto.WriteState(t.ctrl, proto.ParamExchange) != nil {
		return Plan{}, codeClosed
	}
	body, err := proto.ReadFrame(t.ctrl, proto.MaxParamsFrame)
	if err != nil {
		return Plan{}, closedOr(err)
	}
	p, errno := ParsePlan(body)
	if errno != 0 {
		t.sendError(errno)
		return Plan{}, codeParams
	}
	return p, ""
}

// connect sends CREATE_STREAMS, waits for every stream, then TEST_START and TEST_RUNNING.
func (t *test) connect(ctx context.Context, p Plan) string {
	t.mu.Lock()
	t.want = p.Streams
	t.mu.Unlock()
	if proto.WriteState(t.ctrl, proto.CreateStreams) != nil {
		return codeClosed
	}
	tm := t.clk.NewTimer(streamsBound)
	defer tm.Stop()
	select {
	case <-t.full:
	case <-tm.C():
		return codeStreams
	case <-ctx.Done():
		return codeCancelled
	}
	t.deadline(ctrlBound)
	if proto.WriteState(t.ctrl, proto.TestStart) != nil || proto.WriteState(t.ctrl, proto.TestRunning) != nil {
		return codeClosed
	}
	return ""
}

// awaitEnd reads the control connection until TEST_END; past time + omit + grace the test is
// ended with IESERVERTESTDURATIONEXPIRED, as upstream's guard timer.
func (t *test) awaitEnd(p Plan) string {
	t.deadline(time.Duration(p.Seconds+p.Omit)*time.Second + runGrace)
	st, err := proto.ReadState(t.ctrl)
	var ne net.Error
	switch {
	case errors.As(err, &ne) && ne.Timeout():
		t.deadline(ctrlBound)
		t.sendError(errExpired)
		return codeExpired
	case err != nil:
		return closedOr(err)
	case st != proto.TestEnd:
		return codeProtocol
	}
	return ""
}

// results swaps the result objects and ends the test with DISPLAY_RESULTS and IPERF_DONE.
func (t *test) results(p Plan, sum summary) string {
	t.deadline(ctrlBound)
	if proto.WriteState(t.ctrl, proto.ExchangeResults) != nil {
		return codeClosed
	}
	if _, err := proto.ReadFrame(t.ctrl, clientResMax); err != nil {
		return closedOr(err)
	}
	body, err := proto.EncodeResults(sum.results(p))
	if err != nil {
		return codeProtocol
	}
	if proto.WriteFrame(t.ctrl, body) != nil || proto.WriteState(t.ctrl, proto.DisplayResults) != nil {
		return codeClosed
	}
	st, err := proto.ReadState(t.ctrl)
	switch {
	case err != nil:
		return closedOr(err)
	case st != proto.IperfDone:
		return codeProtocol
	}
	return codeDone
}

// sendError sends SERVER_ERROR with the number and errno 0.
func (t *test) sendError(n int32) {
	b := []byte{proto.ServerError.Byte(), 0, 0, 0, 0, 0, 0, 0, 0}
	b[1], b[2], b[3], b[4] = byte(n>>24), byte(n>>16), byte(n>>8), byte(n) // #nosec G115 -- big-endian int32
	_, _ = t.ctrl.Write(b)
}

// closedOr is control_closed for a closed or timed-out connection, else protocol_error.
func closedOr(err error) string {
	if errors.Is(err, proto.ErrProtocol) {
		return codeProtocol
	}
	return codeClosed
}
