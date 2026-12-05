// Package cross is the cross-traffic figure of one speed test (package G7a): the bytes the
// measured link's counter moved beyond the engine's own payload while the test ran, their rate,
// and whether the result is likely disturbed by other traffic. It reads no counter itself: the
// runner samples the link's rx+tx counter before, during and after the run (budget.Sampler) and
// hands the sums in. No capture is involved.
//
// Python reference: nmb/probe/cross_traffic.py (ForeignTrafficMonitor, watch) aborts a
// scheduled run when other devices' traffic stays above the idle threshold for three samples;
// it stores nothing with the result. Here the figure is stored with every measured row of the
// general build (the router build is left unchanged), so a person's run is flagged too, and
// the run is never aborted by it.
package cross

import (
	"encoding/json"
	"math"
	"time"
)

// Named limits of the verdict.
const (
	// OverheadShare is the share of the engine's payload that headers, ACKs and retransmits add
	// on the wire (TCP over Ethernet: about 4 % headers plus 2 % ACKs); bytes up to it are not
	// other traffic for the verdict.
	OverheadShare = 0.10
	// DisturbedBps is the other-traffic rate from which a result is flagged (1 Mbit/s, the
	// Python traffic gate's default idle limit order).
	DisturbedBps = 1_000_000
	// minElapsed is the shortest run a rate is given for; a shorter one is not measured.
	minElapsed = 500 * time.Millisecond
	// Member is the name of the figure in raw_json (beside the engine's own members).
	Member = "cross_traffic"
)

// Figure is one run's cross traffic. OtherBytes includes the protocol overhead of the test
// itself; Disturbed compares only what is above OverheadShare.
type Figure struct {
	OtherBytes uint64 `json:"other_bytes"`
	OtherBps   int64  `json:"other_bps"`
	Disturbed  bool   `json:"disturbed"`
	// WANOtherBytes is what the gateway's WAN counters (UPnP, package GAPS-4) moved beyond the
	// engine's payload: other devices' traffic the box's own link does not see; nil: not read.
	WANOtherBytes *uint64 `json:"wan_other_bytes,omitempty"`
}

// Input is what the runner knows after a run.
type Input struct {
	CounterBytes uint64        // the link's rx+tx delta over the run
	CounterKnown bool          // at least two good counter reads
	EngineBytes  uint64        // the engine's own payload, both directions
	EngineRan    bool          // the engine returned a result, so its bytes are known
	Elapsed      time.Duration // monotonic time from the first to the last counter read
	WANBytes     uint64        // the gateway's WAN rx+tx delta over the run (UPnP)
	WANKnown     bool          // both WAN reads answered
}

// Of is the figure of a run; ok false when it was not measured (counter unreadable, engine
// bytes not known, run too short): then nothing is stored, never a zero.
func Of(in Input) (Figure, bool) {
	if !in.CounterKnown || !in.EngineRan || in.Elapsed < minElapsed {
		return Figure{}, false
	}
	var other uint64
	if in.CounterBytes > in.EngineBytes {
		other = in.CounterBytes - in.EngineBytes
	}
	secs := in.Elapsed.Seconds()
	f := Figure{OtherBytes: other, OtherBps: rate(other, secs)}
	allowance := uint64(math.Min(float64(in.EngineBytes)*OverheadShare, math.MaxUint64/2))
	if other > allowance {
		f.Disturbed = rate(other-allowance, secs) >= DisturbedBps
	}
	if in.WANKnown {
		var wan uint64
		if in.WANBytes > in.EngineBytes {
			wan = in.WANBytes - in.EngineBytes
		}
		f.WANOtherBytes = &wan
		if wan > allowance {
			f.Disturbed = f.Disturbed || rate(wan-allowance, secs) >= DisturbedBps
		}
	}
	return f, true
}

// rate is bytes over secs as bit/s, bounded to int64.
func rate(bytes uint64, secs float64) int64 {
	bps := float64(bytes) * 8 / secs
	if bps >= math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(bps)
}

// FromRaw reads the figure back from a row's raw_json; ok false when the row has none or it is
// malformed.
func FromRaw(raw []byte) (Figure, bool) {
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil {
		return Figure{}, false
	}
	m, has := doc[Member]
	if !has {
		return Figure{}, false
	}
	var p struct {
		OtherBytes *uint64 `json:"other_bytes"`
		OtherBps   *int64  `json:"other_bps"`
		Disturbed  *bool   `json:"disturbed"`
		WAN        *uint64 `json:"wan_other_bytes"`
	}
	if json.Unmarshal(m, &p) != nil || p.OtherBytes == nil || p.OtherBps == nil || p.Disturbed == nil || *p.OtherBps < 0 {
		return Figure{}, false
	}
	return Figure{OtherBytes: *p.OtherBytes, OtherBps: *p.OtherBps, Disturbed: *p.Disturbed, WANOtherBytes: p.WAN}, true
}
