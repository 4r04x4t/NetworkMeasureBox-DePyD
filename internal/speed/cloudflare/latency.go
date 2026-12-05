//go:build !router

package cloudflare

import (
	"context"
	"slices"
	"time"

	"nmb/internal/clock"
)

// handshake times one bound TCP connect to the run's resolved address (no DNS in the span,
// M06-R2) and closes the socket at once (no TLS). ok false: the connect failed.
func (r *run) handshake(ctx context.Context) (time.Duration, clock.Mono, bool) {
	start := r.req.Clock.Mono()
	c, err := r.dialTCP(ctx)
	if err != nil {
		return 0, start, false
	}
	d := r.req.Clock.Mono().Sub(start)
	r.closed(c, 0, 0)
	_ = c.Close()
	return d, start, true
}

// idle takes idleSamples handshakes idleInterval apart before any load (brief 4.3).
func (r *run) idle(ctx context.Context) {
	var got []float64
	for i := range idleSamples {
		if i > 0 && r.req.Clock.Sleep(ctx, idleInterval) != nil {
			break
		}
		if d, _, ok := r.handshake(ctx); ok {
			got = append(got, ms(d))
		}
	}
	r.mu.Lock()
	r.rec.LatencyIdleMs = got
	r.mu.Unlock()
}

// probe takes a handshake every probeInterval while ctx (the phase) runs; a sample counts as
// loaded only when its handshake started inside [from, to) (M06-R3). The probes keep their
// cadence from the phase's start: the handshake's own time is not added to the wait (the wait
// after it was, so the probes drifted by one handshake each and fewer fell inside the window).
// A handshake longer than the interval skips the slots it covered.
func (r *run) probe(ctx context.Context, from, to clock.Mono, out *loaded) {
	clk := r.req.Clock
	next := clk.Mono().Add(probeInterval)
	for clk.Sleep(ctx, max(next.Sub(clk.Mono()), 0)) == nil {
		for now := clk.Mono(); !next.After(now); {
			next = next.Add(probeInterval)
		}
		d, start, ok := r.handshake(ctx)
		if ctx.Err() != nil {
			return
		}
		inside := !start.Before(from) && start.Before(to)
		switch {
		case !ok && inside:
			out.fails++
		case ok && inside:
			out.samples = append(out.samples, ms(d))
		}
	}
}

// loaded is one direction's loaded latency samples.
type loaded struct {
	samples []float64
	fails   int
}

// median of samples; nil without samples (never a stand-in).
func median(s []float64) *float64 {
	if len(s) == 0 {
		return nil
	}
	c := slices.Clone(s)
	slices.Sort(c)
	m := c[len(c)/2]
	if len(c)%2 == 0 {
		m = (c[len(c)/2-1] + c[len(c)/2]) / 2
	}
	return &m
}

// jitter is the mean absolute difference of consecutive samples; nil with fewer than two.
func jitter(s []float64) *float64 {
	if len(s) < 2 {
		return nil
	}
	var sum float64
	for i := 1; i < len(s); i++ {
		d := s[i] - s[i-1]
		if d < 0 {
			d = -d
		}
		sum += d
	}
	j := sum / float64(len(s)-1)
	return &j
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
