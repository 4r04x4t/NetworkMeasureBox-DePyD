//go:build !router

package routerd

import (
	"nmb/internal/probe/engine"
	"nmb/internal/probe/result"
)

// chainSamples hands every request's outcome to ProbeConfig.Samples as well (the general
// build's history database, package S-02x; brief C-02 2.5: the store computes the minutes from
// the raw samples). Samples must not block: it runs on the engine's goroutine.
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
}
