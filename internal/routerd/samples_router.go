//go:build router

package routerd

import (
	"nmb/internal/probe/engine"
	"nmb/internal/probe/outage"
)

// probeExtra and daemonExtra are empty on the router: it keeps no history database
// (samples_general.go).
type (
	probeExtra  struct{}
	daemonExtra struct{}
	outageExtra struct{}
)

func (*daemon) chainSamples(*ProbeConfig, *engine.Deps) {}

func (*daemon) historyStop() {}

func (*outageWatch) noteOutage(outage.Event) {}
