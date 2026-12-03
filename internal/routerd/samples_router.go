//go:build router

package routerd

import "nmb/internal/probe/engine"

// probeExtra is empty on the router: it keeps no history database (samples_general.go).
type probeExtra struct{}

// chainSamples does nothing on the router.
func chainSamples(*ProbeConfig, *engine.Deps) {}
