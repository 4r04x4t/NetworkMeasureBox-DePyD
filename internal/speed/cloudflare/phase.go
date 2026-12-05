//go:build !router

package cloudflare

import (
	"context"
	"sync"

	"nmb/internal/clock"
	"nmb/internal/speed"
)

// dirResult is one direction's outcome.
type dirResult struct {
	down     bool
	streams  []*stream
	taking   int // streams that took part
	windowNs uint64
	bytes    uint64
	rate     *uint64
	reason   speed.Reason
	impBps   uint64 // the refused figure of an impossible result
	lat      loaded
}

// phase runs one direction (brief 4.2 steps 1, 3, 4): 4 connections opened in parallel within
// connectTimeout, all streams start at t0, the window is [t0+2 s, t0+8 s].
func (r *run) phase(ctx context.Context, down bool) *dirResult {
	res := &dirResult{down: down}
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conns := r.prepare(pctx)
	if len(conns) < streams {
		for _, c := range conns {
			c.close()
		}
		res.reason = ReasonConnectFailed
		if ctx.Err() != nil {
			res.reason = speed.ReasonCancelled
		}
		return res
	}
	clk := r.req.Clock
	t0 := clk.Mono()
	from, to := t0.Add(warmup), t0.Add(phaseLen)
	var wg sync.WaitGroup
	for i, c := range conns {
		st := newStream(r, down, i)
		res.streams = append(res.streams, st)
		wg.Add(1)
		go func() { defer wg.Done(); st.run(pctx, c) }()
	}
	res.taking = len(res.streams)
	wg.Add(2)
	go func() { defer wg.Done(); r.probe(pctx, from, to, &res.lat) }()
	go func() { defer wg.Done(); r.watch(pctx, res.streams) }()
	r.window(pctx, res, from, to)
	cancel()
	wg.Wait()
	r.judge(ctx, res)
	return res
}

// prepare opens the phase's connections in parallel; those that failed are left out.
func (r *run) prepare(ctx context.Context) []*tconn {
	out := make([]*tconn, streams)
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c, err := r.open(ctx); err == nil {
				out[i] = c
			}
		}()
	}
	wg.Wait()
	var ok []*tconn
	for _, c := range out {
		if c != nil {
			ok = append(ok, c)
		}
	}
	return ok
}

// window sleeps to the window's start and end and keeps the delivered bytes at both marks and
// the measured window length (deadline jitter included).
func (r *run) window(ctx context.Context, res *dirResult, from, to clock.Mono) {
	clk := r.req.Clock
	if clk.Sleep(ctx, from.Sub(clk.Mono())) != nil {
		return
	}
	ta := clk.Mono()
	start := make([]uint64, len(res.streams))
	for i, st := range res.streams {
		st.mark(ta, to)
		start[i] = st.delivered()
	}
	if clk.Sleep(ctx, to.Sub(clk.Mono())) != nil {
		return
	}
	tb := clk.Mono()
	var sum uint64
	for i, st := range res.streams {
		st.freeze()
		sum += st.delivered() - start[i]
	}
	res.bytes = sum
	res.windowNs = uint64(tb.Sub(ta)) // #nosec G115 -- monotonic, tb after ta
}

// judge applies the status rule of brief 4.5 to one direction.
func (r *run) judge(ctx context.Context, res *dirResult) {
	switch {
	case r.refused.Load() != nil:
		res.reason = speed.ReasonServerRefused
		return
	case r.budget.Load():
		res.reason = speed.ReasonDataBudget
		return
	case ctx.Err() != nil:
		res.reason = speed.ReasonCancelled
		return
	case res.windowNs < uint64(minWindow):
		res.reason = ReasonWindowShort
		return
	}
	// Python's shape (owner, 2026-12-05): the bytes of every stream in the window count. On the
	// Pi's line the edge leaves a 3rd and 4th connection without a first byte and the others
	// stall for a second or two between requests (live, 2026-12-05), so no stream covers 95 %
	// of the window alone. The direction is lost only when the streams together carried less
	// than one whole window (summed connected time).
	var covered uint64
	for _, st := range res.streams {
		covered += st.coveredNs(res.windowNs)
	}
	if covered*1000 < res.windowNs*minCoverPermille {
		res.reason = ReasonStreamLoss
		return
	}
	if res.bytes == 0 {
		res.reason = speed.ReasonNoData // nothing moved in the window: no value, never 0 bit/s
		return
	}
	rate := Rate(res.bytes, res.windowNs)
	if lk := r.req.Link.SpeedBps; lk > 0 && impossible(rate, lk) {
		res.impBps, res.reason = rate, speed.ReasonImpossibleResult
		return
	}
	res.rate = &rate
}
