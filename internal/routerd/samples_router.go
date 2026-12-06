//go:build router

package routerd

import (
	"io"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/outage"
	"nmb/internal/speedstore"
	"nmb/internal/status"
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

// geoMembers are the router's GeoIP country and Wi-Fi regulatory domains (package RTGAPS).
func (*daemon) geoMembers() []status.Member { return geoStatus(readGeoState(geoStatePath)) }

// geoStatePath is the router's GeoIP and Wi-Fi regulatory state, written by root's
// /usr/libexec/nmb-geo (package RTGAPS): lines mode=, geo=, kernel=, effective=.
const geoStatePath = "/var/run/nmb-geo"

// geoStatus turns the checked state into status members.
func geoStatus(kv []kvString) []status.Member {
	out := make([]status.Member, 0, len(kv))
	for _, p := range kv {
		out = append(out, status.Member{Name: p.name, Value: p.value})
	}
	return out
}
