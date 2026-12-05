//go:build !router

package iperfpub

import (
	"context"
	"nmb/internal/clock"
	"slices"
	"sync"
	"time"
)

// Bounds of a probe: per server and for the whole round, and the connects at once.
const (
	DefaultParallel = 16
	DefaultTimeout  = 2 * time.Second
	DefaultTotal    = 12 * time.Second
	maxParallel     = 32
)

// Connect opens and closes one TCP connection to addr and gives the time the handshake took
// (measured on the monotonic clock).
type Connect func(ctx context.Context, addr string) (time.Duration, error)

// Result is one server's probe: the connect time only when it answered (absent, never 0, when
// it did not).
type Result struct {
	Server
	Reachable bool     `json:"reachable"`
	RTTMs     *float64 `json:"rtt_ms,omitempty"`
}

// Prober probes servers with at most Parallel connects at once, each within Timeout, the
// whole round within Total; zero values take the defaults.
type Prober struct {
	Clock    clock.Clock // bounds each connect and the round
	Connect  Connect
	Parallel int
	Timeout  time.Duration
	Total    time.Duration
}

func (p Prober) bounds() (int, time.Duration, time.Duration) {
	par, one, all := p.Parallel, p.Timeout, p.Total
	if par <= 0 || par > maxParallel {
		par = DefaultParallel
	}
	if one <= 0 {
		one = DefaultTimeout
	}
	if all <= 0 {
		all = DefaultTotal
	}
	return par, one, all
}

// Probe connects to each server and gives the results in the servers' order. A server not
// reached before the round's end is unreachable.
func (p Prober) Probe(ctx context.Context, servers []Server) []Result {
	par, one, all := p.bounds()
	ctx, cancel := p.Clock.WithTimeout(ctx, all)
	defer cancel()
	out := make([]Result, len(servers))
	slots := make(chan struct{}, par)
	var wg sync.WaitGroup
	for i, s := range servers {
		out[i].Server = s
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			out[i] = p.one(ctx, s, one)
		}()
	}
	wg.Wait()
	return out
}

func (p Prober) one(ctx context.Context, s Server, d time.Duration) Result {
	ctx, cancel := p.Clock.WithTimeout(ctx, d)
	defer cancel()
	r := Result{Server: s}
	if p.Connect == nil {
		return r
	}
	took, err := p.Connect(ctx, s.Addr())
	if err != nil || ctx.Err() != nil || took <= 0 {
		return r
	}
	ms := float64(took.Microseconds()) / 1000
	r.Reachable, r.RTTMs = true, &ms
	return r
}

// Best is the reachable result with the lowest connect time (the first in list order on a
// tie); false when none answered.
func Best(rs []Result) (Result, bool) {
	reach := slices.DeleteFunc(slices.Clone(rs), func(r Result) bool { return !r.Reachable || r.RTTMs == nil })
	if len(reach) == 0 {
		return Result{}, false
	}
	return slices.MinFunc(reach, func(a, b Result) int {
		switch {
		case *a.RTTMs < *b.RTTMs:
			return -1
		case *a.RTTMs > *b.RTTMs:
			return 1
		}
		return 0
	}), true
}
