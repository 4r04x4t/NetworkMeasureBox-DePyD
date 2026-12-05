//go:build !router

package llmbundle

import (
	"context"
	"errors"
	"math"
	"net/netip"
	"time"

	"nmb/internal/trace"
)

// The MTR of a fresh bundle (Python ran "mtr --report"): the traceroute's datagram prober (no
// raw socket, no outside tool), one pass to find the path, then more cycles over the hops found
// until the cycles are done or the context ends; the cycles done so far are the result.

// Bounds of the MTR.
const (
	MTRCycles    = 10
	mtrMaxHops   = 20
	mtrSilentRun = 4 // silent hops in a row after the last answer end the path
)

var errNoPath = errors.New("no hop answered")

// hopAcc collects one hop's probes.
type hopAcc struct {
	addr netip.Addr
	sent int
	rtts []float64
}

func (h *hopAcc) add(r trace.Reply, err error) {
	h.sent++
	if err != nil || r.Kind == trace.KindNone {
		return
	}
	if !h.addr.IsValid() {
		h.addr = r.From
	}
	h.rtts = append(h.rtts, float64(r.RTT)/float64(time.Millisecond))
}

// MTR runs the multi-sample trace with open's prober.
func MTR(ctx context.Context, open trace.Opener, dst netip.Addr, cycles int) (MTRResult, error) {
	p, err := open(trace.MethodICMP, dst)
	if err != nil {
		if p, err = open(trace.MethodUDP, dst); err != nil {
			return MTRResult{}, err
		}
	}
	defer func() { _ = p.Close() }()
	seq := uint16(0)
	hops := findPath(ctx, p, &seq)
	if len(hops) == 0 {
		return MTRResult{}, errNoPath
	}
	done := 1
	for ; done < cycles && ctx.Err() == nil; done++ {
		for i := range hops {
			seq++
			r, err := p.Probe(ctx, i+1, seq)
			if ctx.Err() != nil {
				break
			}
			hops[i].add(r, err)
		}
	}
	return MTRResult{Target: dst, Cycles: done, Hops: summarize(hops)}, nil
}

// findPath probes each hop once until the destination, an unreachable answer, the hop limit or
// mtrSilentRun silent hops after the last answer.
func findPath(ctx context.Context, p trace.Prober, seq *uint16) []*hopAcc {
	var hops []*hopAcc
	lastAnswer := 0
	for ttl := 1; ttl <= mtrMaxHops && ctx.Err() == nil; ttl++ {
		*seq++
		r, err := p.Probe(ctx, ttl, *seq)
		h := &hopAcc{}
		h.add(r, err)
		hops = append(hops, h)
		if err == nil && r.Kind != trace.KindNone {
			lastAnswer = ttl
		}
		if err == nil && (r.Kind == trace.KindReached || r.Kind == trace.KindUnreachable) || ttl-lastAnswer >= mtrSilentRun {
			break
		}
	}
	return hops[:lastAnswer]
}

// summarize turns the probes into the report's figures.
func summarize(hops []*hopAcc) []MTRHop {
	out := make([]MTRHop, 0, len(hops))
	for i, h := range hops {
		m := MTRHop{N: i + 1, Addr: h.addr, Sent: h.sent, Lost: h.sent - len(h.rtts)}
		if len(h.rtts) > 0 {
			m.Last, m.Best, m.Worst = h.rtts[len(h.rtts)-1], h.rtts[0], h.rtts[0]
			sum := 0.0
			for _, v := range h.rtts {
				sum += v
				m.Best, m.Worst = math.Min(m.Best, v), math.Max(m.Worst, v)
			}
			m.Avg = sum / float64(len(h.rtts))
			for _, v := range h.rtts {
				m.SDev += (v - m.Avg) * (v - m.Avg)
			}
			m.SDev = math.Sqrt(m.SDev / float64(len(h.rtts)))
		}
		out = append(out, m)
	}
	return out
}
