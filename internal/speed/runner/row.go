package runner

import (
	"encoding/json"
	"math"

	"nmb/internal/clock"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speedstore"
)

// Row statuses (F-04b 3.4).
const (
	statusOK      = "ok"
	statusError   = "error"
	statusSkipped = "skipped_busy"
	// statusNotRun is a summary's status when no row was stored for a reason that writes none.
	statusNotRun = "not_run"
)

// engineCode is the one engine of this runner (F-04b 3.4).
const engineCode = "iperf3"

// rowBase is what every row of one server's run carries from the runner.
type rowBase struct {
	host string
	ts   int64
	m0   clock.Mono
}

// lastResult is the status's last result (brief M-04a R13).
type lastResult struct {
	known       bool
	ts          int64
	status      string
	reason      speed.Reason
	down, up    *int64
	cpuLimited  *bool
	budgetAfter bool
}

// statusOf maps an engine's result to the row (M-04 3.6.1, 3.6.4; brief M-04a D4): store false
// for a scheduled run's busy or unreachable server, which writes no row.
func statusOf(res speed.Result, o budget.Origin) (status string, reason speed.Reason, store bool) {
	measured := res.DownBps != nil || res.UpBps != nil
	switch {
	case res.Reason == "":
		return statusOK, "", true
	case res.Reason == speed.ReasonPartial:
		return statusError, res.Reason, true
	case res.Reason == speed.ReasonDataBudget && !measured:
		return statusSkipped, res.Reason, true
	case o == budget.OriginScheduled && (res.Reason == speed.ReasonServerBusy || res.Reason == speed.ReasonServerUnreachable):
		return statusError, res.Reason, false
	default:
		return statusError, res.Reason, true
	}
}

// storeResult stores the row of an engine run that its context did not end.
func (r *Runner) storeResult(j *job, b rowBase, res speed.Result, u *usageRun) {
	if res.NoRow {
		r.noRow(j, res.Reason, b.host)
		return
	}
	status, reason, store := statusOf(res, j.origin)
	store = store || r.keepRow(j)
	row := r.baseRow(j, b, status, reason)
	if status != statusSkipped {
		engineValues(&row, res, u != nil && u.ran)
		r.rowExtras(&row, res, j)
	}
	if status == statusError && reason != speed.ReasonPartial {
		clearMeasured(&row)
	}
	l := lastResult{known: true, ts: b.ts, status: status, reason: reason, down: row.DownBps, up: row.UpBps}
	if res.CPU.Known {
		l.cpuLimited = &res.CPU.Limited
	}
	l.budgetAfter = budgetAfterWindow(res.RawJSON)
	sum := RowSummary{Engine: r.codeOf(j), ServerHost: b.host, Status: status, ReasonCode: string(reason),
		DownBps: row.DownBps, UpBps: row.UpBps, CPULimited: l.cpuLimited}
	if u != nil {
		n := int64(min(u.counted, math.MaxInt64)) // #nosec G115 -- bounded
		sum.BytesUsed = &n
	}
	if !store {
		sum.Status = statusNotRun
		r.addRow(j, sum, l)
		return
	}
	sum.ID, sum.Stored = r.append(row, res.RawJSON, runnerRaw(j, u, l.budgetAfter))
	r.addRow(j, sum, l)
}

// abortRow stores the row of a run its context ended (M-04 3.6.2, 3.11): aborted, the cause, no
// measured value, no bytes, whatever the engine returned.
func (r *Runner) abortRow(j *job, host string, ts int64, m0 clock.Mono, reason speed.Reason, u *usageRun) {
	row := r.baseRow(j, rowBase{host: host, ts: ts, m0: m0}, statusSkipped, reason)
	sum := RowSummary{Engine: r.codeOf(j), ServerHost: host, Status: statusSkipped, ReasonCode: string(reason)}
	sum.ID, sum.Stored = r.append(row, nil, runnerRaw(j, u, false))
	r.addRow(j, sum, lastResult{known: true, ts: ts, status: statusSkipped, reason: reason})
}

// skipRow stores the row of a run that did not start (M-04 3.6.2): skipped, the reason, the
// facts only. host "" is a job-wide skip (busy).
func (r *Runner) skipRow(j *job, host string, reason speed.Reason) {
	r.skipRowAs(j, host, reason, statusSkipped)
}

// skipRowAs is skipRow with the status the summary shows.
func (r *Runner) skipRowAs(j *job, host string, reason speed.Reason, shown string) {
	ts := r.o.Clock.Wall().UnixMilli()
	row := r.baseRow(j, rowBase{host: host, ts: ts}, statusSkipped, reason)
	row.DurationMs = nil
	sum := RowSummary{Engine: r.codeOf(j), ServerHost: host, Status: shown, ReasonCode: string(reason)}
	sum.ID, sum.Stored = r.append(row, nil, runnerRaw(j, nil, false))
	r.addRow(j, sum, lastResult{known: true, ts: ts, status: shown, reason: reason})
}

// errorRow stores the row of an engine that could not start for a reason of the box's own
// configuration: error, the reason, the facts only.
func (r *Runner) errorRow(j *job, reason speed.Reason) {
	ts := r.o.Clock.Wall().UnixMilli()
	row := r.baseRow(j, rowBase{ts: ts}, statusError, reason)
	row.DurationMs = nil
	sum := RowSummary{Engine: r.codeOf(j), Status: statusError, ReasonCode: string(reason)}
	sum.ID, sum.Stored = r.append(row, nil, runnerRaw(j, nil, false))
	r.addRow(j, sum, lastResult{known: true, ts: ts, status: statusError, reason: reason})
}

// noRow records a reason that writes no row (M-04 3.6.4): the job's summary and the status only.
func (r *Runner) noRow(j *job, reason speed.Reason, host string) {
	ts := r.o.Clock.Wall().UnixMilli()
	r.addRow(j, RowSummary{Engine: r.codeOf(j), ServerHost: host, Status: statusNotRun, ReasonCode: string(reason)},
		lastResult{known: true, ts: ts, status: statusNotRun, reason: reason})
}

// noRowSilent records a throttled skip summary without emitting a speedtest_result log line.
func (r *Runner) noRowSilent(j *job, reason speed.Reason, host string) {
	ts := r.o.Clock.Wall().UnixMilli()
	r.recordRow(j, RowSummary{Engine: r.codeOf(j), ServerHost: host, Status: statusNotRun, ReasonCode: string(reason)},
		lastResult{known: true, ts: ts, status: statusNotRun, reason: reason}, false)
}

// baseRow is the runner's columns of a row (M-04 3.6.5, brief M-04a R7, R14).
func (r *Runner) baseRow(j *job, b rowBase, status string, reason speed.Reason) speedstore.Row {
	trig, _ := triggerOf(j.origin)
	row := speedstore.Row{TS: b.ts, Trigger: trig, Status: status, Engine: r.codeOf(j)}
	cycle := j.cycleTS
	if cycle == 0 || cycle > b.ts {
		cycle = b.ts
	}
	row.CycleTS = &cycle
	if b.host != "" {
		row.ServerHost = ptr(b.host)
	}
	if reason != "" {
		row.ReasonCode = ptr(string(reason))
	}
	if b.m0 != (clock.Mono{}) {
		if d := r.o.Clock.Mono().Sub(b.m0); d >= 0 {
			row.DurationMs = ptr(d.Milliseconds())
		}
	}
	if r.o.NMBVersion != "" {
		row.NMBVersion = ptr(r.o.NMBVersion)
	}
	if v := r.versionOf(j); v != "" {
		row.EngineVersion = ptr(v)
	}
	return row
}

// engineValues are the engine's columns (M-04 3.6.5): each only when the engine gave it; the
// bytes only when the engine ran and reported them (round 2 minor 2: NULL, never 0).
func engineValues(row *speedstore.Row, res speed.Result, bytesKnown bool) {
	row.DownBps = bps(res.DownBps)
	row.UpBps = bps(res.UpBps)
	row.Retransmits = res.Retrans
	row.UpLoadedLatMs = finite(res.UpLoadedMs)
	row.TCPWindow = res.TCPWindow
	if res.Streams != nil && *res.Streams > 0 {
		n := int64(*res.Streams)
		if row.DownBps != nil {
			row.StreamsDown = &n
		}
		if row.UpBps != nil {
			row.StreamsUp = &n
		}
	}
	if res.IPVersion != nil {
		row.IPVersion = ptr(int64(*res.IPVersion))
	}
	if res.ServerIP != "" {
		row.ServerIP = ptr(res.ServerIP)
	}
	if bytesKnown {
		row.BytesDown = ptr(int64(min(res.Usage.BytesDown, math.MaxInt64))) // #nosec G115 -- bounded
		row.BytesUp = ptr(int64(min(res.Usage.BytesUp, math.MaxInt64)))     // #nosec G115 -- bounded
	}
}

// clearMeasured drops the measured columns of a failed row (an engine that kept a value on a
// failure cannot store it: F-04b 3.5.5, M-04 3.6.1).
func clearMeasured(row *speedstore.Row) {
	row.DownBps, row.UpBps, row.PingUs, row.JitterUs, row.LossPct = nil, nil, nil, nil, nil
	row.DownLoadedLatMs, row.UpLoadedLatMs, row.StreamsDown, row.StreamsUp = nil, nil, nil, nil
}

func bps(v *float64) *int64 {
	if v == nil || math.IsNaN(*v) || *v < 0 || *v >= math.MaxInt64 {
		return nil
	}
	return ptr(int64(math.Round(*v)))
}

func finite(v *float64) *float64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	return v
}

func ptr[T any](v T) *T { return &v }

// budgetAfterWindow reads the engine record's budget_exceeded_after_window (M-09a N-2).
func budgetAfterWindow(raw []byte) bool {
	var m struct {
		BudgetAfter bool `json:"budget_exceeded_after_window"`
	}
	return len(raw) > 0 && json.Unmarshal(raw, &m) == nil && m.BudgetAfter
}
