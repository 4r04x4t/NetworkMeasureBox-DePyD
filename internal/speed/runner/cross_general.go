//go:build !router

package runner

import (
	"encoding/json"

	"nmb/internal/clock"
	"nmb/internal/speed/cross"
)

// withCross adds the run's other traffic on the link (package G7a) to the engine's record as
// its cross_traffic member, when it was measured; m0 is the run's start, before the first
// counter read. A record that is not an object is left as it is (rawOf marks it).
func (r *Runner) withCross(raw []byte, u usageRun, m0 clock.Mono) []byte {
	f, ok := cross.Of(cross.Input{CounterBytes: u.counter.Bytes, CounterKnown: u.counter.Known,
		EngineBytes: u.engine, EngineRan: u.ran, Elapsed: r.o.Clock.Mono().Sub(m0)})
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
