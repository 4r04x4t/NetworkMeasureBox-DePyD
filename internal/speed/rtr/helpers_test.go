//go:build !router

package rtr

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"net"
	"sync"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/testbed/clock"
)

const (
	testUA      = "NetworkMeasureBox/0.0.0-test"
	testControl = "https://control.test"
)

// bed is one test's engine, clock, network and fakes.
type bed struct {
	t    *testing.T
	clk  *clock.FakeClock
	net  *fakeNet
	ca   testCA
	ctl  *fakeControl
	srv  *fakeRMBT
	st   *memState
	logs []string
	cfg  Config
	mu   sync.Mutex
}

func seeded() func([]byte) error {
	var mu sync.Mutex
	r := rand.NewChaCha8([32]byte{9})
	return func(p []byte) error {
		mu.Lock()
		defer mu.Unlock()
		_, _ = r.Read(p)
		return nil
	}
}

// newBed starts the fake control server (control.test:443) and the fake RMBT server
// (rmbt.test:443, also reached as other.test and 192.0.2.10) with consent given for the service.
func newBed(t *testing.T) *bed {
	clk := newClock()
	b := &bed{t: t, clk: clk, net: &fakeNet{to: map[string]string{}, fail: map[string]bool{}}, ca: newCA(t),
		ctl: newControl(), st: newMem(), cfg: Config{ControlURL: testControl}}
	b.srv = &fakeRMBT{clk: clk, upgrade: true, token: b.ctl.params["test_token"].(string),
		pingNS: []int64{3_000_000, 1_000_000, 2_000_000, 6_000_000}, perKiB: time.Millisecond}
	ctlAddr := listen(t, b.ca.srv, b.ctl.serve)
	rmbtAddr := listen(t, b.ca.srv, func(c net.Conn) { b.srv.serve(c) })
	b.net.to["control.test:443"] = ctlAddr
	for _, h := range []string{"rmbt.test:443", "other.test:443", "192.0.2.10:443", "192.0.2.11:443"} {
		b.net.to[h] = rmbtAddr
	}
	return b
}

func (b *bed) engine() *Engine {
	b.t.Helper()
	e, err := New(Deps{Random: seeded(), Version: testUA, State: b.st, Roots: b.ca.pool,
		Logf: func(c string) { b.mu.Lock(); b.logs = append(b.logs, c); b.mu.Unlock() }}, b.cfg)
	if err != nil {
		b.t.Fatalf("New: %v", err)
	}
	return e
}

func (b *bed) accept() {
	b.t.Helper()
	if err := Accept(b.st, b.cfg.ControlURL, b.ctl.terms, "https://control.test/tc.html", b.clk.Wall()); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bed) request() speed.Request {
	return speed.Request{Dial: b.net.dial, Clock: b.clk, Budget: speed.Budget{Decided: true, Unlimited: true},
		Trigger: speed.TriggerPerson, Meter: &speed.Meter{}}
}

func (b *bed) run(req speed.Request) speed.Result {
	b.t.Helper()
	res, err := b.engine().Run(context.Background(), req)
	if err != nil {
		b.t.Fatalf("Run: %v", err)
	}
	return res
}

func rec(t *testing.T, res speed.Result) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(res.RawJSON, &m); err != nil {
		t.Fatalf("raw_json: %v", err)
	}
	return m
}
