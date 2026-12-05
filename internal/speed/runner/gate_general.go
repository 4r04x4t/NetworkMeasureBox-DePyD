//go:build !router

package runner

import (
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/portalstate"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// The traffic gate (package AUTO; Python probe/traffic_gate.py@ad3758c, runner.py@ad3758c:1071):
// before a scheduled job's first engine the default route's link is sampled over gateWindow; a
// rate above the threshold skips the job (a skipped row, reason traffic_gated, at most one an
// hour; the schedule tries again). A person's run is never gated. A rate that cannot be read
// gates nothing (the gate's state shows it as not known).

// ReasonTrafficGated is the skip reason of a gated scheduled job.
const ReasonTrafficGated speed.Reason = "traffic_gated"

// The gate's figures (Python traffic_gate.py: the percent floor 200 kb/s for the box's own
// background traffic, the fixed mode's floor 100 kb/s).
const (
	gateWindow       = 3 * time.Second
	gatePercentFloor = 200
	gateFixedFloor   = 100
	kbitPerMbit      = 1000
	bitsPerByte      = 8
)

// Bases of a threshold.
const (
	GateBasisContract = "contract" // percent of isp.contract_down_mbps
	GateBasisFixed    = "fixed"    // traffic_gate.threshold_kbps
	// GateBasisNoContract: percent mode without a contract falls back to the fixed threshold.
	GateBasisNoContract = "fixed_no_contract"
)

// GateStatus is the gate's newest sample (Status.Gate); Known false before one.
type GateStatus struct {
	Known            bool
	TS               int64 // wall ms of the sample
	RateKbps         int64
	ThresholdKbps    int64
	Basis            string
	Gated            bool
	Unreadable       bool // the counters could not be read: nothing was gated
	GatedTotal       uint64
	LastGatedTS      int64
	Mode             string
	ConfiguredPct    float64
	ConfiguredKbps   int64
	ContractDownMbps float64
	// State is the gate now (LOGFIX 6): GateStateWaiting while a scheduled job samples the
	// link, then idle, busy (the job was skipped) or unknown (the counters could not be read).
	State string
	Link  string // the link sampled
}

// States of the gate (GateStatus.State).
const (
	GateStateWaiting = "waiting"
	GateStateIdle    = "idle"
	GateStateBusy    = "busy"
	GateStateUnknown = "unknown"
)

// gateLogEvery: each gate event is logged at most once in this time (the schedule's jobs are
// minutes apart; a short schedule would otherwise fill the log).
const gateLogEvery = time.Minute

// Threshold is the gate's threshold in kb/s and its basis; ok false when the gate is off.
func (g Gate) Threshold() (kbps int64, basis string, ok bool) {
	switch g.Mode {
	case GateFixed:
		return max(g.Kbps, gateFixedFloor), GateBasisFixed, true
	case GatePercent:
		if g.ContractDownMbps > 0 && g.Percent > 0 {
			v := int64(g.ContractDownMbps * kbitPerMbit * g.Percent / 100)
			return max(v, gatePercentFloor), GateBasisContract, true
		}
		return max(g.Kbps, gateFixedFloor), GateBasisNoContract, true
	}
	return 0, "", false
}

// gated samples the link of a scheduled job and reports whether the job is to be skipped. Each
// step is logged (gate_wait_start, gate_idle, gate_busy_skip; Python traffic_gate.py logged the
// wait, its outcome and the rates) and shown in the status while it lasts.
func (r *Runner) gated(j *job) bool {
	g := r.autoOf().Gate
	limit, basis, on := g.Threshold()
	if j.origin != budget.OriginScheduled || !on {
		return false
	}
	link := ""
	if t, _, ok := r.defaultLink(); ok {
		link = t.link
	}
	st := GateStatus{Known: true, TS: r.o.Clock.Wall().UnixMilli(), ThresholdKbps: limit, Basis: basis,
		Mode: g.Mode, ConfiguredPct: g.Percent, ConfiguredKbps: g.Kbps, ContractDownMbps: g.ContractDownMbps,
		State: GateStateWaiting, Link: link}
	r.setGate(st, false)
	r.gateLog("gate_wait_start", kv{"iface", link}, kv{"threshold_kbps", limit}, kv{"mode", g.Mode})
	m0 := r.o.Clock.Mono()
	rate, ok := r.sampleRate(j)
	if j.ctx.Err() != nil {
		return false
	}
	st.RateKbps, st.Unreadable = rate, !ok
	st.Gated = ok && rate > limit
	st.State = gateState(ok, st.Gated)
	r.setGate(st, st.Gated)
	switch st.State {
	case GateStateBusy:
		r.gateLog("gate_busy_skip", kv{"iface", link}, kv{"rate_kbps", rate}, kv{"threshold_kbps", limit}, kv{"engine", r.codeOf(j)})
	case GateStateIdle:
		r.gateLog("gate_idle", kv{"waited_s", int64(r.o.Clock.Mono().Sub(m0) / time.Second)}, kv{"rate_kbps", rate})
	}
	return st.Gated
}

func gateState(readable, gated bool) string {
	switch {
	case !readable:
		return GateStateUnknown
	case gated:
		return GateStateBusy
	}
	return GateStateIdle
}

// setGate stores the gate's state, carrying the totals; gated counts a skip now.
func (r *Runner) setGate(st GateStatus, gated bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	prev := r.gen.gate
	st.GatedTotal, st.LastGatedTS = prev.GatedTotal, prev.LastGatedTS
	if gated {
		st.GatedTotal++
		st.LastGatedTS = st.TS
	}
	r.gen.gate = st
}

// gateLog queues one gate line, at most one per event in gateLogEvery.
func (r *Runner) gateLog(event string, values ...kv) {
	key := "log|" + event
	now := r.o.Clock.Mono()
	r.mu.Lock()
	if r.gen.configNotes == nil {
		r.gen.configNotes = map[string]clock.Mono{}
	}
	last, seen := r.gen.configNotes[key]
	note := !seen || now.Sub(last) >= gateLogEvery
	if note {
		r.gen.configNotes[key] = now
	}
	r.mu.Unlock()
	if note {
		r.logq.add(logLine{level: levelInfo, event: event, values: values})
	}
}

// sampleRate is the default route's link's rx+tx rate over gateWindow in kb/s.
func (r *Runner) sampleRate(j *job) (int64, bool) {
	t, _, ok := r.defaultLink()
	if !ok {
		return 0, false
	}
	b0, err := r.o.Links.Bytes(t.link)
	if err != nil {
		return 0, false
	}
	m0 := r.o.Clock.Mono()
	if r.o.Clock.Sleep(j.ctx, gateWindow) != nil {
		return 0, false
	}
	b1, err := r.o.Links.Bytes(t.link)
	secs := r.o.Clock.Mono().Sub(m0).Seconds()
	if err != nil || b1 < b0 || secs <= 0 {
		return 0, false // a counter that went back (the link came up again) is no rate
	}
	return int64(float64(b1-b0) * bitsPerByte / kbitPerMbit / secs), true
}

// ReasonCaptivePortal is the skip reason of a job while a captive portal holds the uplink.
const ReasonCaptivePortal speed.Reason = "captive_portal"

// PortalHeld says whether a captive portal holds the uplink (nmb-netd's published state).
var PortalHeld = func() bool { return portalstate.HeldUplink(portalstate.File) }

// gateRow books a gated job: a skipped row at most once an hour, the summary otherwise.
func (r *Runner) gateRow(j *job) { r.noteRow(j, ReasonTrafficGated) }

// noteRow books a skipped job: a skipped row of reason at most once an hour, the summary otherwise.
func (r *Runner) noteRow(j *job, reason speed.Reason) {
	key := "gate|" + string(reason)
	now := r.o.Clock.Mono()
	r.mu.Lock()
	if r.gen.configNotes == nil {
		r.gen.configNotes = map[string]clock.Mono{}
	}
	last, seen := r.gen.configNotes[key]
	note := !seen || now.Sub(last) >= capNoteEvery
	if note {
		r.gen.configNotes[key] = now
	}
	r.mu.Unlock()
	if note {
		r.skipRow(j, "", reason)
		return
	}
	r.noRow(j, reason, "")
}
