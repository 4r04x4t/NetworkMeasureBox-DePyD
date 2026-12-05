//go:build !router

package ookla

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"

	"nmb/internal/speed"
)

// Server failover (OOKLA-FAILOVER; owner 2026-12-04): when a run on a chosen server id fails on
// the server's side (Ookla knows no such server; the connect to it or its handshake failed or
// timed out before any result), the next id of speedtest.server_fallback is tried, then (with
// speedtest.server_fallback_auto) the program's own choice. At most MaxTries program starts in
// one run; a failure of the line or of this box (no name resolution, no route, Ookla's own
// configuration not reachable, a refusal, a cancel, our deadline) ends the run as before.
const (
	MaxTries    = 3
	MaxFallback = 5
)

// Try is one start of a run: the server id asked (0 = the program's choice) and its class.
type Try struct {
	ID    uint32 `json:"id"`
	Class Class  `json:"class"`
}

// Report is what a run tried: every try in order and whether the last one measured.
type Report struct {
	Tries    []Try
	Measured bool
}

// serverTexts are the program's messages of a server that did not answer (curl's words in the
// CLI's log; S-06); a "Configuration - " message is Ookla's own service, not the server.
var serverTexts = []string{"Couldn't connect", "Timeout was reached", "Cannot open socket", "Cannot read from socket",
	"Connection refused", "Handshake", "handshake", "Latency test failed"}

// lineTexts are failures of the line or the box: never a reason to try another server.
var lineTexts = []string{"Failed to resolve", "Network is unreachable", "No route to host", "Configuration - Couldn't",
	"Configuration - Timeout", "Configuration - Cannot"}

// ServerSide says whether a run's outcome is the server's fault: Ookla named no such server,
// or the program could not reach or speak to the server (exit not 0, no result).
func ServerSide(o Output) bool {
	if o.Cancelled || o.TimedOut || o.StartFailed || o.Unavailable || o.HomeUnwritable || o.Overflow || o.Exit == 0 {
		return false
	}
	switch Classify(o.Exit, o.Stdout, o.Stderr) {
	case ClassServerNotFound:
		return true
	case ClassNetwork, ClassEngineError:
		msgs := messages(o.Stdout, o.Stderr)
		if anyContainsList(msgs, lineTexts) {
			return false
		}
		return anyContainsList(msgs, serverTexts)
	}
	return false
}

// plan is the ids of a run in order: the chosen id, its fallbacks (valid, not repeated) and the
// program's choice (0), at most MaxTries. Without a chosen id the run is the program's choice.
func (e *Engine) plan() []uint32 {
	first := e.deps.ServerID
	if first == 0 {
		return []uint32{0}
	}
	out := []uint32{first}
	for _, id := range e.deps.Fallback[:min(len(e.deps.Fallback), MaxFallback)] {
		if id >= 1 && id <= maxServerID && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if e.deps.FallbackAuto {
		out = append(out, 0)
	}
	return out[:min(len(out), MaxTries)]
}

// runPlan starts the program for each id of the plan until one is not the server's fault.
func (e *Engine) runPlan(ctx context.Context, iface string, start []netip.Addr) (res speed.Result) {
	ids := e.plan()
	var tries []Try
	for i, id := range ids {
		e.cur = id
		e.log("ookla_start")
		out := e.deps.Exec(ctx, iface, id)
		last := i == len(ids)-1 || ctx.Err() != nil
		if !last && ServerSide(out) {
			tries = append(tries, Try{ID: id, Class: Classify(out.Exit, out.Stdout, out.Stderr)})
			e.log("ookla_server_fallback")
			continue
		}
		r := e.finish(out, iface, start)
		tries = append(tries, Try{ID: id, Class: classOf(out)})
		if len(tries) > 1 {
			r = e.withFallback(r, tries)
		}
		if e.deps.Report != nil {
			e.deps.Report(Report{Tries: tries, Measured: r.Reason == "" || r.Down != nil && r.Down.Measured || r.Up != nil && r.Up.Measured})
		}
		return r
	}
	return failed(ReasonEngineError) // no plan: unreachable
}

// classOf is the class of an outcome, with the conditions Classify does not see.
func classOf(o Output) Class {
	switch {
	case o.Cancelled, o.TimedOut, o.StartFailed, o.Unavailable, o.HomeUnwritable:
		return ClassEngineError
	case o.Overflow:
		return ClassBadOutput
	}
	return Classify(o.Exit, o.Stdout, o.Stderr)
}

// withFallback adds the tries to the run's record.
func (e *Engine) withFallback(r speed.Result, tries []Try) speed.Result {
	rec, ok := rawRecord(r.RawJSON)
	if !ok {
		return r
	}
	from := tries[0].ID
	rec.Tries, rec.FallbackFrom, rec.FallbackReason = tries, &from, tries[0].Class
	return e.withRecord(r, &rec)
}

// FallbackOf reads a row's raw_json: the id first asked for and why it failed (ok false: none).
func FallbackOf(raw []byte) (from uint32, reason Class, used *int64, ok bool) {
	rec, good := rawRecord(raw)
	if !good || rec.FallbackFrom == nil || !strings.HasPrefix(string(rec.Engine), Code) {
		return 0, "", nil, false
	}
	return *rec.FallbackFrom, rec.FallbackReason, rec.ServerID, true
}

func rawRecord(raw []byte) (record, bool) {
	var rec record
	if len(raw) == 0 || json.Unmarshal(raw, &rec) != nil {
		return record{}, false
	}
	return rec, true
}
