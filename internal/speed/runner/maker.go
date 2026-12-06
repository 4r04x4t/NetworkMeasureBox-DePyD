package runner

import (
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
)

// reasonEngineConfig is the skip reason of an engine whose settings refused it (R14).
const reasonEngineConfig speed.Reason = "engine_config"

// EngineMaker is one engine of the set beside iPerf3 (on the router: LibreSpeed, RTPARITY).
type EngineMaker struct {
	Code    string // the engine code (F-04b): the row's engine
	Version string // the row's engine_version
	// Make makes the engine from a read of the settings (once per job); an error writes the
	// engine's engine_config row (R14).
	Make func(speedconf.Settings) (speed.Engine, error)
	// Bounds are the engine's deadline and budget overshoot with these settings (D9).
	Bounds func(speedconf.Settings) (deadline time.Duration, overshoot uint64)
	// MinInterval, when set, is the least time between two attempts of a run a person did not
	// start (Ookla's hourly rule); nil or 0 = none.
	MinInterval func(speedconf.Settings) time.Duration
	// Direction is what the router runs of it ("" = both; the brokered engines: down only).
	Direction speed.Direction
}

// defaultLink is the link of the default route, IPv4 first, with its facts.
func (r *Runner) defaultLink() (target, int, bool) {
	for _, family := range []int{4, 6} {
		link, err := r.routeOf(family)
		if err != nil {
			continue
		}
		facts, err := r.o.Links.Facts(link)
		if err != nil {
			return target{}, 0, false
		}
		return target{link: link, facts: facts}, family, true
	}
	return target{}, 0, false
}
