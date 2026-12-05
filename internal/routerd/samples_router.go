//go:build router

package routerd

import (
	"io"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/outage"
	"nmb/internal/speedstore"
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

func (*daemon) openHistory() {}

// runnerStore is the file store alone on the router.
func (dm *daemon) runnerStore() *speedstore.Store { return dm.speed.store }

func (*daemon) importFiles() {}

type resultsExtra struct{}

func (*ResultsDeps) offline(io.Writer) bool { return false }

func (*daemon) historyRows() func(int64, int) ([]speedstore.Row, bool, bool) { return nil }
