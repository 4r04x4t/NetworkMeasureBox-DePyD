//go:build !router

package runner

import (
	"context"
	"encoding/json"
	"math"

	"nmb/internal/clock"
	"nmb/internal/speed/cross"
)

// withCross adds the run's other traffic on the link (package G7a) to the engine's record as
// its cross_traffic member, when it was measured; m0 is the run's start, before the first
// counter read. A record that is not an object is left as it is (rawOf marks it).
func (r *Runner) withCross(raw []byte, u usageRun, m0 clock.Mono, w wanRead) []byte {
	f, ok := cross.Of(cross.Input{CounterBytes: u.counter.Bytes, CounterKnown: u.counter.Known,
		EngineBytes: u.engine, EngineRan: u.ran, Elapsed: r.o.Clock.Mono().Sub(m0), WANBytes: w.delta(), WANKnown: w.known()})
	if !ok {
		return raw
	}
	m := map[string]json.RawMessage{}
	if len(raw) > 0 && (json.Unmarshal(raw, &m) != nil || m == nil) {
		return raw
	}
	b, err := json.Marshal(f)
	if err != nil {
		return raw
	}
	m[cross.Member] = b
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

// wanRead is the gateway's WAN counter before and after a run (package GAPS-4).
type wanRead struct {
	before, after uint64
	ok0, ok1      bool
}

// wanStart reads the counter before a run; no reader: not known.
func (r *Runner) wanStart(ctx context.Context) wanRead {
	if r.o.WAN == nil {
		return wanRead{}
	}
	v, ok := r.o.WAN(ctx)
	return wanRead{before: v, ok0: ok}
}

// wanEnd reads it after the run.
func (r *Runner) wanEnd(ctx context.Context, w wanRead) wanRead {
	if r.o.WAN != nil && w.ok0 {
		w.after, w.ok1 = r.o.WAN(ctx)
	}
	return w
}

func (w wanRead) known() bool { return w.ok0 && w.ok1 }

// delta is the counter's growth; a counter that went back wrapped at 32 bits (many gateways
// keep 32-bit counters, as Python's COUNTER_WRAP) when the old value fits, else it reset: not
// known (zero).
func (w wanRead) delta() uint64 {
	switch {
	case w.after >= w.before:
		return w.after - w.before
	case w.before <= math.MaxUint32:
		return w.after + (math.MaxUint32 + 1) - w.before
	}
	return 0
}
