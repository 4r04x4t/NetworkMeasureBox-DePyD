//go:build !router

package runner

import (
	"time"

	"nmb/internal/clock"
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
}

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

// gated samples the link of a scheduled job and reports whether the job is to be skipped.
func (r *Runner) gated(j *job) bool {
	g := r.autoOf().Gate
	limit, basis, on := g.Threshold()
	if j.origin != budget.OriginScheduled || !on {
		return false
	}
	st := GateStatus{Known: true, TS: r.o.Clock.Wall().UnixMilli(), ThresholdKbps: limit, Basis: basis,
		Mode: g.Mode, ConfiguredPct: g.Percent, ConfiguredKbps: g.Kbps, ContractDownMbps: g.ContractDownMbps}
	rate, ok := r.sampleRate(j)
	if j.ctx.Err() != nil {
		return false
	}
	st.RateKbps, st.Unreadable = rate, !ok
	st.Gated = ok && rate > limit
	r.mu.Lock()
	prev := r.gen.gate
	st.GatedTotal, st.LastGatedTS = prev.GatedTotal, prev.LastGatedTS
	if st.Gated {
		st.GatedTotal++
		st.LastGatedTS = st.TS
	}
	r.gen.gate = st
	r.mu.Unlock()
	return st.Gated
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

// gateRow books a gated job: a skipped row at most once an hour, the summary otherwise.
func (r *Runner) gateRow(j *job) {
	key := "gate|" + string(ReasonTrafficGated)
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
		r.skipRow(j, "", ReasonTrafficGated)
		return
	}
	r.noRow(j, ReasonTrafficGated, "")
}
