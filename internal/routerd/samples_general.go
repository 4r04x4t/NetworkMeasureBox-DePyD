//go:build !router

package routerd

import (
	"context"
	"io"
	"nmb/internal/ipc"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/outage"
	"nmb/internal/probe/result"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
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
	// Speed takes each speed-test row the result store accepted (with its id); it must not block.
	Speed(speedstore.Row)
	// Import starts the one-time import of the file history with the result store's rows.
	Import([]speedstore.Row)
	// Rows reads the database's speed rows with an id above after, oldest first (speed.results
	// with the database's ids, package S-02y); false: not read.
	Rows(after int64, limit int) ([]speedstore.Row, bool, bool)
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

// openHistory opens the history before the speed runner and the probe start (both feed it). A
// history that cannot be opened leaves the daemon measuring without it.
func (dm *daemon) openHistory() {
	cfg := dm.probe
	if cfg == nil || cfg.History == nil {
		return
	}
	h, err := cfg.History(dm.clock)
	if err != nil || h == nil {
		dm.log.emit(record{level: levelWarn, event: eventProbeUnavailable, msg: "history database not opened",
			values: []kv{{"reason", "history"}}})
		return
	}
	dm.hist = h
}

// runnerStore is the speed runner's result store: the file store, and the history behind it.
func (dm *daemon) runnerStore() runner.Store {
	if dm.hist == nil {
		return dm.speed.store
	}
	return speedTee{Store: dm.speed.store, hist: dm.hist}
}

// speedTee appends to the file store and hands each accepted row, with its id, to the history.
type speedTee struct {
	*speedstore.Store
	hist HistorySink
}

func (t speedTee) Append(row speedstore.Row) (int64, error) {
	id, err := t.Store.Append(row)
	if err == nil {
		row.ID = id
		t.hist.Speed(row)
	}
	return id, err
}

// chainSamples hands the history the probe's outcomes as well as the outage engine.
func (dm *daemon) chainSamples(_ *ProbeConfig, deps *engine.Deps) {
	h := dm.hist
	if h == nil {
		return
	}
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

// importFiles hands the history the result store's rows once the store is open (the history
// imports the file history once, below the minute it was opened).
func (dm *daemon) importFiles() {
	if dm.hist == nil || dm.speed.store == nil {
		dm.importNoSpeed()
		return
	}
	var rows []speedstore.Row
	after := int64(0)
	for range 1 << 12 {
		p, err := dm.speed.store.Rows(after, speedstore.MaxPageRows)
		if err != nil || len(p.Rows) == 0 {
			break
		}
		rows = append(rows, p.Rows...)
		after = p.Rows[len(p.Rows)-1].ID
		if !p.More {
			break
		}
	}
	dm.hist.Import(rows)
}

func (dm *daemon) importNoSpeed() {
	if dm.hist != nil {
		dm.hist.Import(nil)
	}
}

// resultsExtra is the general build's fallback of --results and --outages: Offline prints the
// history database's rows (opened read-only) when the daemon cannot be reached; false: it
// could not either, and the dial's refusal stands.
type resultsExtra struct {
	Offline func(out io.Writer) bool
}

func (d *ResultsDeps) offline(out io.Writer) bool { return d.Offline != nil && d.Offline(out) }

// historyResults serves speed.results from the database when the history is open, so the CLI,
// the bot and the web page number the rows alike (package S-02y). The file store's page gives
// the store code and the usage; its rows are replaced. A failed read is the file store's page.
func (dm *daemon) historyResults(h ipc.Handler) ipc.Handler {
	return func(ctx context.Context, req *ipc.Request) (any, error) {
		out, err := h(ctx, req)
		page, ok := out.(speedstore.Page)
		if err != nil || !ok || dm.hist == nil {
			return out, err
		}
		var a speedstore.Args
		if len(req.Args) > 0 {
			if req.Decode(&a) != nil {
				return out, err
			}
		}
		limit := a.Limit
		if limit == 0 {
			limit = speedstore.MaxPageRows
		}
		rows, more, read := dm.hist.Rows(a.AfterID, limit)
		if !read {
			return out, err
		}
		page.Rows, page.More = rows, more
		return page, nil
	}
}
