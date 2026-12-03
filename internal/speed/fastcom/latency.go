//go:build !router

package fastcom

import (
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/plainhttp"
)

// latency measures every target in turn (brief 3.1 P4): the TCP connect, then on the same
// keep-alive connection one warm-up range/0-0 and latencyTimed timed ones, gap apart.
func (r *run) latency(ctx context.Context, ts []*target) {
	for _, t := range ts {
		if ctx.Err() != nil {
			return
		}
		r.latencyOf(ctx, t)
	}
}

func (r *run) latencyOf(ctx context.Context, t *target) {
	c, err := r.dial(ctx, t.ep, false)
	if err != nil {
		t.addError(string(reasonOf(err)))
		return
	}
	defer c.close()
	t.peer = c.peer
	ms := toMs(c.dialed)
	t.connectMs = &ms
	for i := 0; i <= latencyTimed; i++ {
		d, err := r.ping(ctx, c, t)
		if err != nil {
			t.addError(string(reasonOf(err)))
			return
		}
		if i > 0 {
			t.samplesMs = append(t.samplesMs, toMs(d))
		}
		if i < latencyTimed && r.req.Clock.Sleep(ctx, r.e.tm.gap) != nil {
			return
		}
	}
}

// ping is one range/0-0 round trip on c (request, head, the tiny body).
func (r *run) ping(ctx context.Context, c *hconn, t *target) (time.Duration, error) {
	clk := r.req.Clock
	t0 := clk.Mono()
	if err := r.send(c, "GET", t.request(probeRange), 0); err != nil {
		return 0, err
	}
	h, err := r.head(ctx, c, r.e.tm.head)
	if err != nil {
		if ref := refusalOf(err); ref != nil {
			r.refuse(ref)
		}
		return 0, err
	}
	if _, err := readAll(c, h, 1<<10); err != nil {
		return 0, err
	}
	if h.Close {
		return 0, fail(speed.ReasonServerTerminated, errors.New("connection closed by the server"))
	}
	return clk.Mono().Sub(t0), nil
}

// byLatency is the reachable targets closest first, then the rest (Python uses every target
// when none answered, PY 398).
func byLatency(ts []*target) []*target {
	out := slices.Clone(ts)
	sort.SliceStable(out, func(i, j int) bool {
		a, aok := out[i].latencyMs()
		b, bok := out[j].latencyMs()
		if aok != bok {
			return aok
		}
		return aok && a < b
	})
	return out
}

// probe is the loaded latency of one direction (brief 3.1 P7, F-M07-5): a separate connection
// to the closest target sends range/0-0 every probeEvery from the warm-up's end to the window's
// end; a probe without an answer within probeLimit enters as probeLimit (a lower bound) and is
// counted.
type probe struct {
	samplesMs []float64
	timeouts  int
}

func (r *run) probe(ctx context.Context, t *target, from time.Duration, out *probe) {
	clk := r.req.Clock
	if clk.Sleep(ctx, from) != nil {
		return
	}
	var c *hconn
	defer func() {
		if c != nil {
			c.close()
		}
	}()
	for ctx.Err() == nil {
		next := clk.Mono().Add(r.e.tm.probeEvery)
		if c == nil {
			c, _ = r.dial(ctx, t.ep, false)
		}
		if c != nil {
			r.probeOnce(ctx, c, t, out, &c)
		}
		wait := next.Sub(clk.Mono())
		if wait > 0 && clk.Sleep(ctx, wait) != nil {
			return
		}
	}
}

func (r *run) probeOnce(ctx context.Context, c *hconn, t *target, out *probe, cp **hconn) {
	pctx, cancel := r.req.Clock.WithTimeout(ctx, r.e.tm.probeLimit)
	defer cancel()
	d, err := r.ping(pctx, c, t)
	if ctx.Err() != nil {
		return // the window ended: no sample
	}
	if err != nil {
		c.close()
		*cp = nil
		if errors.Is(pctx.Err(), context.DeadlineExceeded) || reasonOf(err) == speed.ReasonTimeout {
			out.samplesMs = append(out.samplesMs, toMs(r.e.tm.probeLimit))
			out.timeouts++
		}
		return
	}
	out.samplesMs = append(out.samplesMs, toMs(d))
}

func toMs(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// keepAlive: the head allows the next request.
func keepAlive(h plainhttp.Head) bool { return !h.Close && (h.Chunked || h.ContentLength >= 0) }
