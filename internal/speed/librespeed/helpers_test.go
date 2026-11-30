//go:build !router

package librespeed

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/testbed/clock"
)

const testUA = "NetworkMeasureBox/0.0.0-test"

// seeded is a deterministic random source (tests only).
func seeded() func([]byte) error {
	var mu sync.Mutex
	r := rand.NewChaCha8([32]byte{7})
	return func(p []byte) error {
		mu.Lock()
		defer mu.Unlock()
		_, _ = r.Read(p)
		return nil
	}
}

// memStore is an in-memory cache store.
type memStore struct {
	mu    sync.Mutex
	b     []byte
	saves int
}

func (m *memStore) Load() ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.b, m.b != nil
}

func (m *memStore) Save(b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.b, m.saves = append([]byte(nil), b...), m.saves+1
	return nil
}

// bed is one test's engine, clock, network and fakes.
type bed struct {
	t        *testing.T
	clk      *clock.FakeClock
	net      *fakeNet
	ca       testCA
	cfg      Config
	deps     Deps
	progress chan struct{}
	step     time.Duration
	logs     []string
	servers  []*fakeSrv
	pre      func() // runs in the driver before it starts stepping
	hold     func() // runs in the driver before each step
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: clock.New(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), nil), net: newNet(),
		ca: newCA(t), progress: make(chan struct{}, 1), step: 100 * time.Millisecond}
	b.net.sleep, b.net.now = b.clk.Sleep, b.clk.Wall
	b.cfg = DefaultConfig()
	b.cfg.ListURL = ""
	b.deps = Deps{Random: seeded(), Version: testUA, Roots: b.ca.pool, Logf: func(c string) { b.logs = append(b.logs, c) }}
	return b
}

// serve starts a fake backend reached at address (host:port); tls when https.
func (b *bed) serve(address string, https bool) *fakeSrv {
	cfg := b.ca.srv
	if !https {
		cfg = nil
	}
	s := startFake(b.t, cfg)
	s.progress = b.progress
	b.net.to[address] = s.addr()
	b.servers = append(b.servers, s)
	return s
}

func (b *bed) request() speed.Request {
	return speed.Request{Dial: b.net.dial, Clock: b.clk, Budget: speed.Budget{Decided: true, Unlimited: true},
		Plan: speed.Plan{Direction: speed.DirectionBoth}, Meter: &speed.Meter{}}
}

// run runs the engine while a driver steps the fake clock: only when a goroutine sleeps on it
// (stagger, grace, window, retry, fake connect delay) and, with progress set, only after the
// fake servers moved data since the last step, so every window holds transfers.
func (b *bed) run(req speed.Request, progress bool) speed.Result {
	b.t.Helper()
	e, err := New(b.deps, b.cfg)
	if err != nil {
		b.t.Fatalf("New: %v", err)
	}
	b.startAll()
	done := make(chan struct{})
	go b.drive(done, progress)
	res, err := e.Run(context.Background(), req)
	close(done)
	if err != nil {
		b.t.Fatalf("Run: %v", err)
	}
	return res
}

func (b *bed) drive(done chan struct{}, progress bool) {
	if b.pre != nil {
		b.pre()
	}
	for {
		select {
		case <-done:
			return
		default:
		}
		if b.clk.BlockUntilWaiters(1, 0) != nil {
			continue
		}
		if progress {
			b.awaitProgress()
		}
		if b.hold != nil {
			b.hold()
		}
		b.clk.Advance(b.step)
	}
}

func rec(t *testing.T, res speed.Result) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(res.RawJSON, &m); err != nil {
		t.Fatalf("raw_json: %v", err)
	}
	return m
}

func paths(reqs []fakeReq, suffix string) []fakeReq {
	var out []fakeReq
	for _, r := range reqs {
		p, _, _ := strings.Cut(r.Target, "?")
		if strings.HasSuffix(p, suffix) {
			out = append(out, r)
		}
	}
	return out
}

// awaitProgress waits until a fake server moved data, or at most 1 s of real time (bounded
// through the test bed's own wait, the one real-time wait hermeticcheck allows): a run whose
// servers send nothing (a dead stream in its retry pause) still moves on.
func (b *bed) awaitProgress() {
	stall := make(chan struct{})
	go func() {
		_ = b.clk.BlockUntilWaiters(1<<20, time.Second)
		close(stall)
	}()
	select {
	case <-b.progress:
	case <-stall:
	}
}

// startAll starts the fake servers (after the test set them up).
func (b *bed) startAll() {
	for _, s := range b.servers {
		s.start()
	}
}
