//go:build router

package routerd

import (
	"slices"
	"strings"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/runner"
	"nmb/internal/status"
)

// The router's side of the engine set (package M-04c, brief M-04c R13): one engine.

// hasEngine: the router's runner needs its engine.
func (rd RunDeps) hasEngine() bool { return rd.Engine != nil || rd.General.HTTP != nil }

// engineDetails: the router's record has no engine set members.
func engineDetails(runner.Status) []status.Member { return nil }

// notOnRouter are the codes of speedtest.mixed_engines the router does not run: Cloudflare and
// fast.com (owner decision 2026-12-08: about 8 Mbit/s over TLS on the 24Kc is no usable result),
// Ookla and RTR (never built for the router).
var notOnRouter = []string{"ookla", "cloudflare", "fastcom", "rtr"}

// noteRemovedEngines writes one line when the settings name engines the router ignores.
func (dm *daemon) noteRemovedEngines(conf speedconf.Settings) {
	var ignored []string
	for _, c := range conf.Speedtest.MixedEngines {
		if slices.Contains(notOnRouter, c) {
			ignored = append(ignored, c)
		}
	}
	if len(ignored) > 0 {
		dm.log.emit(record{level: levelInfo, event: "speed_engines_ignored",
			msg: "speed test engines not on the router are ignored", values: []kv{{"engines", strings.Join(ignored, ",")}}})
	}
}
