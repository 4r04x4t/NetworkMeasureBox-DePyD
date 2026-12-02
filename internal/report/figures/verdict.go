package figures

import (
	"math/bits"

	"nmb/internal/report/figures/dec"
)

// Verdict is NMB's own evaluation against fixed thresholds, not a decision of any authority or
// ISP (REQ-RE-0151). It is a code (spec/codes/verdict.json, proposed: B3), never text to match.
type Verdict string

// The verdicts (metrics.py@ad3758c:687-694).
const (
	Unknown   Verdict = "unknown"
	Compliant Verdict = "compliant"
	Degraded  Verdict = "degraded"
	Breached  Verdict = "breached"
)

// Known reports whether v is one of the four codes; anything else shows as unknown (KF-0389,
// KF-0054).
func (v Verdict) Known() bool {
	switch v {
	case Unknown, Compliant, Degraded, Breached:
		return true
	}
	return false
}

// Verdicts lists every verdict code.
func Verdicts() []Verdict { return []Verdict{Unknown, Compliant, Degraded, Breached} }

// Reason is why the verdict is not compliant.
type Reason string

// The reasons (metrics.py@ad3758c:678-685).
const (
	ReasonUptime Reason = "uptime"
	ReasonLoss   Reason = "loss"
	ReasonSpeed  Reason = "speed"
	ReasonPorts  Reason = "ports"
)

// The thresholds, as exact fractions num/den of 100 % (REQ-CL-0153). The figures are compared
// exactly, not after rounding.
const (
	uptimeDegradedNum, uptimeDegradedDen   = 998, 1000 // uptime < 99.8 %
	uptimeBreachedNum, uptimeBreachedDen   = 99, 100   // uptime < 99.0 %
	lossDegradedNum, lossDegradedDen       = 5, 1000   // loss > 0.5 %
	lossBreachedNum, lossBreachedDen       = 25, 1000  // loss > 2.5 %
	complianceMinNum, complianceMinDen     = 60, 100   // compliance < 60 %
	portVerdictThrottled, portVerdictBlock = "throttled", "blocked"
)

// below reports a/b < num/den (b > 0).
func below(a, b, num, den int64) bool {
	return mulLessU(dec.U64(a), dec.U64(den), dec.U64(b), dec.U64(num))
}

// above reports a/b > num/den (b > 0).
func above(a, b, num, den int64) bool {
	return mulLessU(dec.U64(b), dec.U64(num), dec.U64(a), dec.U64(den))
}

// mulLessU reports a*b < c*d exactly.
func mulLessU(a, b, c, d uint64) bool {
	h1, l1 := bits.Mul64(a, b)
	h2, l2 := bits.Mul64(c, d)
	return h1 < h2 || (h1 == h2 && l1 < l2)
}

// flags are the threshold results; a figure that is not known sets none (it never counts as
// good or bad).
type flags struct {
	known                        bool // loss or compliance known
	upDeg, upBr, lossDeg, lossBr bool
	speedBr, ports               bool
}

func thresholds(rep *Report) flags {
	a, p, s := rep.Availability, rep.Ping, rep.Speed
	f := flags{known: p.LossKnown() || s.Judged > 0, ports: rep.PortsBad > 0}
	if a.Pct.OK {
		up := a.CountedMs - a.OutageMs
		f.upDeg = below(up, a.CountedMs, uptimeDegradedNum, uptimeDegradedDen)
		f.upBr = below(up, a.CountedMs, uptimeBreachedNum, uptimeBreachedDen)
	}
	if p.LossKnown() {
		f.lossDeg = above(p.Lost, p.Sent, lossDegradedNum, lossDegradedDen)
		f.lossBr = above(p.Lost, p.Sent, lossBreachedNum, lossBreachedDen)
	}
	if s.Judged > 0 {
		f.speedBr = below(s.Met, s.Judged, complianceMinNum, complianceMinDen)
	}
	return f
}

// judgeVerdict sets the verdict and its reasons.
func judgeVerdict(rep *Report, ports []PortCheck) {
	for _, p := range ports {
		if p.Verdict == portVerdictThrottled || p.Verdict == portVerdictBlock {
			rep.PortsBad++
		}
	}
	f := thresholds(rep)
	for _, r := range []struct {
		on bool
		r  Reason
	}{{f.upDeg, ReasonUptime}, {f.lossDeg, ReasonLoss}, {f.speedBr, ReasonSpeed}, {f.ports, ReasonPorts}} {
		if r.on {
			rep.Reasons = append(rep.Reasons, r.r)
		}
	}
	switch {
	case !f.known:
		rep.Verdict = Unknown
	case f.upBr || f.lossBr || f.speedBr:
		rep.Verdict = Breached
	case f.upDeg || f.lossDeg || f.ports:
		rep.Verdict = Degraded
	default:
		rep.Verdict = Compliant
	}
}
