//go:build !router

package routerd

import (
	"time"

	"nmb/internal/probe/engine"
	"nmb/internal/probe/result"
)

// probeExtra is the general build's part of ProbeConfig (package S-02x): the history database's
// sink. Samples takes every request's outcome, RTT the round trip of an answered one just before
// its outcome; neither may block (they run on the engine's goroutine).
type probeExtra struct {
	Samples func(result.Result)
	RTT     func(target int, txWallMs int64, rtt time.Duration)
}

// chainSamples hands the outcomes to Samples as well as to the outage engine.
func chainSamples(cfg *ProbeConfig, deps *engine.Deps) {
	if cfg.Samples == nil {
		return
	}
	prev, take := deps.Result, cfg.Samples
	deps.Result = func(r result.Result) {
		if prev != nil {
			prev(r)
		}
		take(r)
	}
	deps.RTT = cfg.RTT
}
