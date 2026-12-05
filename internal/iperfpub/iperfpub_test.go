//go:build !router

package iperfpub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	nmbclock "nmb/internal/clock"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// MISC-A1: the bundled list is the pinned download and parses to servers.
func TestBundledPin(t *testing.T) {
	sum := sha256.Sum256(bundled)
	if hex.EncodeToString(sum[:]) != SourceSHA256 {
		t.Fatalf("servers.json does not match SourceSHA256")
	}
	list, err := Bundled()
	if err != nil || len(list) < 100 {
		t.Fatalf("bundled list: %d %v", len(list), err)
	}
}

// MISC-A2: refusals of the parser: bad hosts, private addresses, bad ports, control text,
// duplicates; a non-list and an oversized list are refused whole.
func TestParseRefusals(t *testing.T) {
	in := `[{"IP/HOST":"10.0.0.1","PORT":"5201"},{"IP/HOST":"bad host.example","PORT":"5201"},
	{"IP/HOST":"a.example","PORT":"0"},{"IP/HOST":"a.example","PORT":"x"},{"IP/HOST":"localhost","PORT":"5201"},
	{"IP/HOST":"A.example","PORT":"5201-5209","SITE":"Paris\u0007"},{"IP/HOST":"a.example","PORT":"5201"},
	{"IP/HOST":"2001:db8::1","PORT":"5201"},{"IP/HOST":"fe80::1","PORT":"5201"},{"IP/HOST":"-a.example","PORT":"5201"}]`
	list, err := Parse([]byte(in))
	if err != nil || len(list) != 2 {
		t.Fatalf("got %+v %v", list, err)
	}
	if list[0] != (Server{Host: "a.example", Port: 5201, Site: "Paris"}) || list[1].Addr() != "[2001:db8::1]:5201" {
		t.Fatalf("got %+v", list)
	}
	for _, bad := range []string{"", "{}", "[", string(make([]byte, maxListBytes+1))} {
		if _, err := Parse([]byte(bad)); !errors.Is(err, ErrList) {
			t.Errorf("%.10q: %v", bad, err)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(bundled)
	f.Add([]byte(`[{"IP/HOST":"a.example","PORT":"1-2"}]`))
	f.Fuzz(func(t *testing.T, b []byte) {
		list, err := Parse(b)
		if err != nil {
			return
		}
		for _, s := range list {
			if !hostOK(s.Host) || s.Port == 0 || len([]rune(s.Site)) > maxTextLen {
				t.Fatalf("kept %+v", s)
			}
		}
	})
}

func servers(n int) []Server {
	out := make([]Server, n)
	for i := range out {
		out[i] = Server{Host: "s" + string(rune('a'+i)) + ".example", Port: 5201}
	}
	return out
}

// MISC-A3: the probe keeps to its parallelism, a server past its timeout is unreachable with
// no time, and Best is the lowest time (the first on a tie).
func TestProbeBoundsAndBest(t *testing.T) {
	var now, peak atomic.Int32
	rtt := map[string]time.Duration{"sa.example:5201": 30 * time.Millisecond, "sb.example:5201": 10 * time.Millisecond,
		"sc.example:5201": 10 * time.Millisecond}
	p := Prober{Clock: nmbclock.New(nil, nil), Parallel: 2, Timeout: 50 * time.Millisecond, Connect: func(ctx context.Context, addr string) (time.Duration, error) {
		if n := now.Add(1); n > peak.Load() {
			peak.Store(n)
		}
		defer now.Add(-1)
		d, ok := rtt[addr]
		if !ok {
			<-ctx.Done() // never answers
			return 0, ctx.Err()
		}
		runtime.Gosched() // hold the slot while the others start
		return d, nil
	}}
	rs := p.Probe(context.Background(), servers(5))
	if peak.Load() > 2 {
		t.Fatalf("%d connects at once", peak.Load())
	}
	if rs[3].Reachable || rs[3].RTTMs != nil || !rs[0].Reachable || *rs[0].RTTMs != 30 {
		t.Fatalf("results %+v", rs)
	}
	if b, ok := Best(rs); !ok || b.Host != "sb.example" {
		t.Fatalf("best %+v", b)
	}
	if _, ok := Best(rs[3:]); ok {
		t.Fatal("best of unreachable servers")
	}
}

// MISC-A4: the round's total bound ends a probe of servers that never answer.
func TestProbeTotalBound(t *testing.T) {
	clk := fake.New(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), nil)
	p := Prober{Clock: clk, Parallel: 1, Timeout: time.Hour, Total: 30 * time.Millisecond,
		Connect: func(ctx context.Context, _ string) (time.Duration, error) { <-ctx.Done(); return 0, ctx.Err() }}
	got := make(chan []Result, 1)
	go func() { got <- p.Probe(context.Background(), servers(10)) }()
	if err := clk.BlockUntilPending(2, 0); err != nil { // the round's bound and the first connect's
		t.Fatal(err)
	}
	clk.Advance(30 * time.Millisecond)
	rs := <-got
	if len(rs) != 10 || rs[9].Host != "sj.example" || rs[0].Reachable {
		t.Fatalf("%+v", rs)
	}
}

// MISC-A5: the switch is off until set, only "on" counts, and Pick probes only while it is on.
func TestPickerSwitch(t *testing.T) {
	var calls atomic.Int32
	p := &Picker{Path: filepath.Join(t.TempDir(), "iperf-best"), List: servers(2),
		Prober: Prober{Clock: nmbclock.New(nil, nil), Connect: func(_ context.Context, addr string) (time.Duration, error) {
			calls.Add(1)
			if addr == "sb.example:5201" {
				return time.Millisecond, nil
			}
			return 0, errors.New("refused")
		}}}
	if _, _, ok := p.Pick(context.Background()); ok || p.On() || calls.Load() != 0 {
		t.Fatal("picked while off")
	}
	if err := p.Set(true); err != nil || !p.On() {
		t.Fatal(err)
	}
	if h, port, ok := p.Pick(context.Background()); !ok || h != "sb.example" || port != 5201 || len(p.Last()) != 2 {
		t.Fatalf("pick %s %d %v", h, port, ok)
	}
	if err := p.Set(false); err != nil || p.On() {
		t.Fatal(err)
	}
	if err := p.Set(false); err != nil {
		t.Fatal("off twice", err)
	}
}
