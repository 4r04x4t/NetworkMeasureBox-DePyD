// Package general runs the speed engines of the general (full) native build (package M-17,
// brief M-17 section 12, M17-R29): which engines a run uses and in what order, each engine's own
// interval, and one foreground run that a person asks for. The router build's scheduled runner
// is internal/speed/runner; the general build's daemon (P-10) is to call Plan for its schedule.
package general

import (
	"slices"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
)

// runOrder is the order of a mixed run: the order of the allowed words of
// speedtest.mixed_engines (Python runner.py 1197-1220; iPerf3 last, LibreSpeed before it).
func runOrder() []string {
	return []string{"ookla", "cloudflare", "fastcom", "rtr", "librespeed", "iperf3"}
}

// all is the automated_engine word of the mixed run.
const all = "all"

// slack is how much earlier than its interval an engine is due again (Python runner.py 816).
const slackMs = 30_000

// LastRun is the start of the newest run of engine that is not skipped: MAX(COALESCE(cycle_ts,
// ts)) of its rows (Python runner.py 813); ok false when it has none.
type LastRun func(engine string) (ms int64, ok bool)

// IntervalMin is the engine's own interval key of [speedtest]; 0 when it has none (every run).
func IntervalMin(st speedconf.Speedtest, engine string) int64 {
	switch engine {
	case "librespeed":
		return st.LibreSpeed.IntervalMin
	case "iperf3":
		return st.Iperf3IntervalMin
	case "cloudflare":
		return st.CloudflareIntervalMin
	case "fastcom":
		return st.FastcomIntervalMin
	case "rtr":
		return st.RTRIntervalMin
	case "ookla":
		return st.OoklaIntervalMin
	}
	return 0
}

// Due is whether a scheduled run of an engine is due under its own interval: always for 0, else
// when its last run started at least interval - 30 s before now (the run's cycle_ts counts, not
// the engine's own start inside it; Python runner.py 806-819).
func Due(intervalMin, lastMs int64, haveLast bool, nowMs int64) bool {
	if intervalMin <= 0 || !haveLast {
		return true
	}
	return nowMs-lastMs >= intervalMin*60_000-slackMs
}

// Plan is the engines of one run in order. engine is the asked engine ("" = automated_engine);
// "all" is the mixed run of the engines this build has. A scheduled mixed run keeps only the
// engines of mixed_engines, and a scheduled run drops every engine whose interval is not over.
func Plan(st speedconf.Speedtest, trig speed.Trigger, engine string, have []string, last LastRun, nowMs int64) []string {
	if engine == "" {
		engine = string(st.AutomatedEngine)
	}
	var out []string
	for _, e := range runOrder() {
		if slices.Contains(have, e) && (engine == e || engine == all && mixedPick(st, trig, e)) {
			out = append(out, e)
		}
	}
	if trig != speed.TriggerScheduled {
		return out
	}
	return slices.DeleteFunc(out, func(e string) bool {
		ms, ok := int64(0), false
		if last != nil {
			ms, ok = last(e)
		}
		return !Due(IntervalMin(st, e), ms, ok, nowMs)
	})
}

// mixedPick: a person's mixed run takes every engine; a scheduled one those of mixed_engines.
func mixedPick(st speedconf.Speedtest, trig speed.Trigger, e string) bool {
	return trig != speed.TriggerScheduled || slices.Contains(st.MixedEngines, e)
}
