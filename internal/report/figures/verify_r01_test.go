package figures

import (
	"math"
	"testing"

	"nmb/internal/probe/outage"
	"nmb/internal/speedstore"
)

// Round 2 of R-01: the verifier's probes (verify/R-01 ac8d225) turned into checks.

// Brief 4.2 checked adds: Sent/Lost sums that would overflow count the row as invalid, and the
// loss is not shown (never a wrapped figure).
func TestVerifyR01_SentOverflow(t *testing.T) {
	in := hourInputs()
	big := int64(math.MaxInt64/2 + 1)
	in.Minutes = []Minute{
		{Target: dnsID, TS: t0, Sent: big, Lost: 0},
		{Target: dnsID, TS: t0 + minuteMs, Sent: big, Lost: big},
	}
	r := Compute(in)
	if r.Ping.Sent < 0 || r.Ping.Lost > r.Ping.Sent || r.Invalid != 1 || !r.Ping.Overflow || r.Ping.LossPct.OK {
		t.Fatalf("ping %+v invalid %d", r.Ping, r.Invalid)
	}
	if r.Ping.LossKnown() || r.Verdict != Unknown {
		t.Fatalf("loss judged after overflow: verdict %s", r.Verdict)
	}
	if len(r.Targets) != 1 || r.Targets[0].LossPct.OK || len(r.Buckets) != 1 || r.Buckets[0].LossPct.OK {
		t.Fatalf("target or bucket loss shown after overflow: %+v %+v", r.Targets, r.Buckets)
	}
}

// A reversed window is empty at its start; nothing is counted or judged.
func TestVerifyR01_ReversedWindow(t *testing.T) {
	in := hourInputs()
	in.Start, in.End = in.End, in.Start
	in.Speed = []speedstore.Row{speedRow(t0+minuteMs, "ok", ip(mbit), nil)}
	r := Compute(in)
	if r.Window != (Window{Start: t0 + hourMs, End: t0 + hourMs}) || r.Availability.Pct.OK ||
		r.Availability.CountedMs != 0 || len(r.Tests) != 0 || r.Verdict == Compliant {
		t.Fatalf("reversed window: %+v %+v %s", r.Window, r.Availability, r.Verdict)
	}
}

// A window longer than MaxWindowMs keeps its end and is cut (bounded arrays).
func TestWindowCut(t *testing.T) {
	r := Compute(Inputs{Window: Window{Start: t0 - 2*MaxWindowMs, End: t0}})
	if !r.WindowCut || r.Start != t0-MaxWindowMs || r.End != t0 {
		t.Fatalf("%+v cut %v", r.Window, r.WindowCut)
	}
}

// Rows outside the window are not looked at: never counted as invalid.
func TestVerifyR01_InvalidOutsideWindow(t *testing.T) {
	in := hourInputs()
	neg := int64(-1)
	in.Speed = []speedstore.Row{{TS: t0 - 10*hourMs, Status: "ok", DownBps: &neg}}
	in.Minutes = append(in.Minutes, Minute{Target: dnsID, TS: t0 - 10*hourMs, Sent: 1, Lost: 2},
		Minute{Target: dnsID, TS: t0 + 2*hourMs, Sent: -1})
	in.Outages = []outage.Row{{StartTS: t0 + 3*hourMs, EndTS: t0 + 2*hourMs}}
	if n := Compute(in).Invalid; n != 0 {
		t.Fatalf("invalid %d", n)
	}
}

// F-05 P15: the share of the exact mean, not of the rounded one (4000 bit/s is 0.00 Mbit/s
// rounded, 0.4 % of 1 Mbit/s exact).
func TestFP15_ShareOfExactMean(t *testing.T) {
	in := hourInputs()
	in.OfferedDown = mbit
	in.Speed = []speedstore.Row{speedRow(t0+1, "ok", ip(4000), nil), speedRow(t0+2, "ok", ip(4000), nil)}
	d := Compute(in).Speed.Down
	if fx(d.Mean) != "0.00" || fx(d.AvgShare.OfOffered) != "0.4" {
		t.Fatalf("mean %s share %s", fx(d.Mean), fx(d.AvgShare.OfOffered))
	}
}

// REQ-RM-0207: a gap of exactly SetupGapMs splits the same setup; one ms less joins it.
func TestREQ_RM_0207_SetupGapBoundary(t *testing.T) {
	a := SetupCodes{Mode: "router"}
	w := Window{Start: t0, End: t0 + hourMs}
	for _, c := range []struct {
		gap  int64
		want int
	}{{SetupGapMs, 2}, {SetupGapMs - 1, 1}} {
		in := []SetupPeriod{{Start: t0, End: t0 + minuteMs, SetupCodes: a},
			{Start: t0 + minuteMs + c.gap, End: t0 + hourMs, SetupCodes: a}}
		out, changed := setupPeriods(in, w)
		if len(out) != c.want || changed {
			t.Errorf("gap %d: %d periods, changed %v", c.gap, len(out), changed)
		}
	}
}
