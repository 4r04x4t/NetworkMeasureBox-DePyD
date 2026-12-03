//go:build router

package routerd

import "nmb/internal/probe/engine"

// chainSamples: the router keeps no history database; ProbeConfig.Samples is never set there.
func chainSamples(*ProbeConfig, *engine.Deps) {}
