//go:build !router

package routerd

import (
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/outage"
	"nmb/internal/probe/result"
)

// HistorySink is the general build's history database as the probe sees it (package S-02x):
// Sample takes every request's outcome, RTT the round trip of an answered one just before its
// outcome (neither may block: they run on the engine's goroutine), and Close writes what is
// queued and closes the database within d.
type HistorySink interface {
	Sample(result.Result)
	RTT(target int, txWallMs int64, rtt time.Duration)
	// Outage takes each transition of the outage engine (ow.mu held: it must not block).
	Outage(outage.Event)
	Close(d time.Duration)
}

// outageExtra is the general build's part of the outage engine's share: the history's sink.
type outageExtra struct {
	sink func(outage.Event)
}

// noteOutage hands one transition to the history (ow.mu held).
func (ow *outageWatch) noteOutage(ev outage.Event) {
	if ow.sink != nil {
		ow.sink(ev)
	}
}

// probeExtra is the general build's part of ProbeConfig: History opens the database on the
// daemon's clock when the probe starts; nil: no history.
type probeExtra struct {
	History func(clock.Clock) (HistorySink, error)
}

// daemonExtra is the general build's part of the daemon: the open history.
type daemonExtra struct {
	hist HistorySink
}

// historyStopBound is the history's share of the stop, after the daemon's own stop line: the
// final rollup and the snapshot to the state folder (brief C-02 2.7, C02-R05). The unit's stop
// timeout (systemd's default 90 s) holds it.
const historyStopBound = 60 * time.Second

// chainSamples opens the history and hands it the probe's outcomes as well as the outage
// engine. A history that cannot be opened leaves the probe measuring without it.
func (dm *daemon) chainSamples(cfg *ProbeConfig, deps *engine.Deps) {
	if cfg.History == nil {
		return
	}
	h, err := cfg.History(dm.clock)
	if err != nil || h == nil {
		dm.log.emit(record{level: levelWarn, event: eventProbeUnavailable, msg: "history database not opened",
			values: []kv{{"reason", "history"}}})
		return
	}
	dm.hist = h
	prev := deps.Result
	deps.Result = func(r result.Result) {
		if prev != nil {
			prev(r)
		}
		h.Sample(r)
	}
	deps.RTT = h.RTT
	if dm.outage != nil {
		dm.outage.sink = h.Outage
	}
}

// historyStop closes the history once the probe has stopped.
func (dm *daemon) historyStop() {
	if dm.hist != nil {
		dm.hist.Close(historyStopBound)
		dm.hist = nil
	}
}
