package librespeed

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/testbed/clock"
)

// probeWith runs one probe of https://a.example/ whose dials take the given fake times in
// order; a negative time is a failed dial. It returns the probe and the number of dials.
func probeWith(t *testing.T, times ...time.Duration) (probe, int) {
	t.Helper()
	clk := clock.New(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), nil)
	e, err := New(Deps{Random: func([]byte) error { return nil }, Version: "t"}, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := ParseServerURL("https://a.example/", true)
	if err != nil {
		t.Fatal(err)
	}
	dials := 0
	dial := func(context.Context, string, string) (net.Conn, error) {
		d := times[dials]
		dials++
		if d < 0 {
			return nil, errors.New("refused")
		}
		clk.Advance(d) // the connect takes d of fake time
		a, b := net.Pipe()
		_ = b.Close()
		return a, nil
	}
	r := &run{e: e, req: &speed.Request{Dial: dial, Clock: clk}}
	return r.probe(context.Background(), srv), dials
}

// SPEED-TUNE: a cold name lookup in the first connect does not rank the server; the shorter of
// the two connects counts.
func TestProbeKeepsWarmConnect(t *testing.T) {
	p, n := probeWith(t, 900*time.Millisecond, 16*time.Millisecond)
	if !p.ok || p.d != 16*time.Millisecond || n != 2 {
		t.Fatalf("probe %+v after %d dials, want 16ms after 2", p, n)
	}
	p, _ = probeWith(t, 20*time.Millisecond, 30*time.Millisecond)
	if !p.ok || p.d != 20*time.Millisecond {
		t.Fatalf("probe %+v, want the shorter first connect", p)
	}
}

// A failed second connect keeps the first; a failed first ends the probe as not connected.
func TestProbeFailedConnects(t *testing.T) {
	if p, _ := probeWith(t, 40*time.Millisecond, -1); !p.ok || p.d != 40*time.Millisecond {
		t.Fatalf("second failed: %+v", p)
	}
	if p, n := probeWith(t, -1, 10*time.Millisecond); p.ok || n != 1 {
		t.Fatalf("first failed: %+v after %d dials", p, n)
	}
}
