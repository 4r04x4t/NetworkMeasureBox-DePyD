//go:build !router

package cloudflare

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/testbed/clock"
)

const testUA = "NetworkMeasureBox/0.0.0-test (cloudflare)"

// Reserved addresses of the fake edge (RFC 5737, RFC 3849).
var (
	edge4 = netip.MustParseAddr("192.0.2.1")
	edge6 = netip.MustParseAddr("2001:db8::1")
)

// seeded is a deterministic random source (tests only).
func seeded(b byte) func([]byte) error {
	return func(p []byte) error {
		r := rand.NewChaCha8([32]byte{b})
		_, _ = r.Read(p)
		return nil
	}
}

// fakeNet is the engine's dialer: every address of the edge goes to the fake edge; it records
// each dial's address and fake time; delay holds dials for a fake-clock time.
type fakeNet struct {
	mu    sync.Mutex
	to    string
	dials []string
	times []time.Time
	fail  func(n int) bool
	delay time.Duration
	lock  *lockstep
	sleep func(context.Context, time.Duration) error
	now   func() time.Time
	woke  chan struct{} // a dial that waited out its fake delay is now connecting
}

func (n *fakeNet) dial(ctx context.Context, network, address string) (net.Conn, error) {
	n.mu.Lock()
	n.dials = append(n.dials, address)
	n.times = append(n.times, n.now())
	k := len(n.dials)
	fail, delay := n.fail, n.delay
	n.mu.Unlock()
	if delay > 0 {
		n.lock.delaying(1)
		err := n.sleep(ctx, delay)
		n.lock.delaying(-1)
		if err != nil {
			return nil, err
		}
	}
	if fail != nil && fail(k) {
		return nil, fmt.Errorf("fake net: refused")
	}
	// the small receive buffer is set before the connect: shrinking it on an open connection
	// leaves the window the peer was offered larger than the buffer, and the sender then waits
	// out 200 ms zero-window probes (that made one test take 22 s of real time).
	d := net.Dialer{Control: func(_, _ string, rc syscall.RawConn) error {
		return rc.Control(func(fd uintptr) {
			_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, sockBuf)
		})
	}}
	n.lock.dialing(1)
	defer n.lock.dialing(-1)
	if delay > 0 && n.woke != nil {
		select { // after dialing(1): the driver's next step waits for this connect
		case n.woke <- struct{}{}:
		default:
		}
	}
	c, err := d.DialContext(ctx, network, n.to)
	if err != nil {
		return nil, err
	}
	tc := c.(*net.TCPConn)
	_ = tc.SetWriteBuffer(sockBuf)
	return n.lock.wrap(tc), nil
}

func (n *fakeNet) dialed() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.dials...)
}

// bed is one test's engine, clock, network and fake edge.
type bed struct {
	t     *testing.T
	clk   *clock.FakeClock
	net   *fakeNet
	ca    testCA
	edge  *fakeEdge
	deps  Deps
	addrs []netip.Addr
	logs  []string
	logMu sync.Mutex
	step  time.Duration
	tune  func(*Engine)
	lock  *lockstep
	// fallbacks counts lock-step waits that ended by the real-time bound.
	fallbacks atomic.Int64
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: clock.New(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), nil), ca: newCA(t),
		step: 50 * time.Millisecond, addrs: []netip.Addr{edge6, edge4}}
	b.edge = startEdge(t, b.ca)
	b.lock = newLockstep()
	b.edge.lock = b.lock
	b.net = &fakeNet{to: b.edge.addr(), sleep: b.clk.Sleep, now: b.clk.Wall, lock: b.lock, woke: make(chan struct{}, 1)}
	b.deps = Deps{Random: seeded(7), UserAgent: testUA, Roots: b.ca.pool, Host: testHost,
		Resolve: func(context.Context, string) ([]netip.Addr, error) { return b.addrs, nil },
		Logf: func(ev, class string) {
			b.logMu.Lock()
			b.logs = append(b.logs, ev+":"+class)
			b.logMu.Unlock()
		}}
	return b
}

func (b *bed) request() speed.Request {
	return speed.Request{Dial: b.net.dial, Clock: b.clk, Budget: speed.Budget{Decided: true, Unlimited: true},
		Plan: speed.Plan{Direction: speed.DirectionBoth}, Meter: &speed.Meter{}}
}

// run runs the engine while a driver steps the fake clock whenever a goroutine sleeps on it,
// after the edge moved data (or 1 s of real time passed), so every window holds transfers.
func (b *bed) run(req speed.Request) speed.Result {
	b.t.Helper()
	return b.runCtx(context.Background(), req)
}

func (b *bed) runCtx(ctx context.Context, req speed.Request) speed.Result {
	b.t.Helper()
	e, err := New(b.deps)
	if err != nil {
		b.t.Fatalf("New: %v", err)
	}
	if b.tune != nil {
		b.tune(e)
	}
	b.edge.start()
	done := make(chan struct{})
	go b.drive(done)
	res, err := e.Run(ctx, req)
	close(done)
	_ = b.edge.ln.Close()
	b.edge.release()
	b.edge.wg.Wait() // every request the client sent is recorded
	if n := b.fallbacks.Load(); n > 0 {
		b.t.Errorf("lock-step: %d clock steps were taken by the real-time bound", n)
	}
	if err != nil {
		b.t.Fatalf("Run: %v", err)
	}
	return res
}

func (b *bed) drive(done chan struct{}) {
	for {
		select {
		case <-done:
			return
		default:
		}
		if b.clk.BlockUntilWaiters(1, 0) != nil {
			continue
		}
		b.awaitProgress()
		select { // a signal from an earlier step is stale
		case <-b.net.woke:
		default:
		}
		p0 := b.clk.Pending()
		b.clk.Advance(b.step)
		if b.clk.Pending() < p0 {
			// a sleep or timer fired: wait until its goroutine is back in a Sleep (the
			// idle loop, the probe, the watch and the coordinator all sleep again), so the
			// next step never runs ahead of a woken goroutine. Bounded; a sleeper that does
			// not sleep again (a phase's end) simply ends the wait. A dial woken from its
			// fake delay does not sleep again either: it says so on woke, and the lock-step
			// then holds the next step until it connected and moved.
			back := make(chan struct{})
			go func() {
				_ = b.clk.BlockUntilPending(p0, 500*time.Millisecond)
				close(back)
			}()
			select {
			case <-back:
			case <-b.net.woke:
			}
		}
	}
}

// awaitProgress waits until every live TLS connection of the edge moved since the last step
// (fake_test.go, lock-step). The bound is the test bed's one real-time wait, there only so a
// broken engine cannot hang the test; a bound that fires is counted in fallbacks, and the
// lock-step tests assert none fired, so no outcome rests on real-time scheduling.
func (b *bed) awaitProgress() {
	if b.lock.allMoved() {
		return
	}
	stop, stall := make(chan struct{}), make(chan struct{})
	defer close(stop)
	go func() {
		if b.clk.Bound(stop, 5*time.Second) {
			close(stall)
		}
	}()
	for !b.lock.allMoved() {
		select {
		case <-b.lock.signal:
		case <-stall:
			b.fallbacks.Add(1)
			b.t.Logf("lock-step bound at %v: %s (waiters %d pending %d)", b.clk.Wall().Format("15:04:05.000"), b.lock.state(), b.clk.Waiters(), b.clk.Pending())
			return
		}
	}
}

func (b *bed) logged() []string {
	b.logMu.Lock()
	defer b.logMu.Unlock()
	return append([]string(nil), b.logs...)
}

// raw decodes the raw record.
func raw(t *testing.T, res speed.Result) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(res.RawJSON, &m); err != nil {
		t.Fatalf("raw_json: %v", err)
	}
	return m
}

func paths(reqs []fakeReq, path string) []fakeReq {
	var out []fakeReq
	for _, r := range reqs {
		p := r.Target
		if i := len(path); len(p) >= i && p[:i] == path {
			out = append(out, r)
		}
	}
	return out
}

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }
