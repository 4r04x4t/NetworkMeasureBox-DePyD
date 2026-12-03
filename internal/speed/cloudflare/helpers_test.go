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
	sleep func(context.Context, time.Duration) error
	now   func() time.Time
}

func (n *fakeNet) dial(ctx context.Context, network, address string) (net.Conn, error) {
	n.mu.Lock()
	n.dials = append(n.dials, address)
	n.times = append(n.times, n.now())
	k := len(n.dials)
	fail, delay := n.fail, n.delay
	n.mu.Unlock()
	if delay > 0 {
		if err := n.sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
	if fail != nil && fail(k) {
		return nil, fmt.Errorf("fake net: refused")
	}
	var d net.Dialer
	return d.DialContext(ctx, network, n.to)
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
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: clock.New(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), nil), ca: newCA(t),
		step: 100 * time.Millisecond, addrs: []netip.Addr{edge6, edge4}}
	b.edge = startEdge(t, b.ca)
	b.net = &fakeNet{to: b.edge.addr(), sleep: b.clk.Sleep, now: b.clk.Wall}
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
		b.clk.Advance(b.step)
	}
}

func (b *bed) awaitProgress() {
	stall := make(chan struct{})
	go func() {
		_ = b.clk.BlockUntilWaiters(1<<20, 50*time.Millisecond)
		close(stall)
	}()
	select {
	case <-b.edge.progress:
	case <-stall:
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
