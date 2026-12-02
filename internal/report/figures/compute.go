package figures

import "nmb/internal/ownaction/spans"

// MaxWindowMs is the longest window Compute takes (400 days); a longer one keeps its end and
// is cut to this length (Report.WindowCut). It bounds the per-minute and per-bucket arrays.
const MaxWindowMs = 400 * 24 * 60 * minuteMs

// TimeBoundMs bounds the window's ends to [-TimeBoundMs, TimeBoundMs] (about 73 million years
// either side of 1970: no wall time lies beyond). Every offset and difference of window times
// then fits in int64, also after aligning to minutes and buckets.
const TimeBoundMs = int64(1) << 61

func clampTime(t int64) int64 { return min(max(t, -TimeBoundMs), TimeBoundMs) }

// normalWindow returns the window Compute uses: ends clamped to TimeBoundMs, a reversed window
// empty at its start, a too long one cut at its start. cut reports a changed window.
func normalWindow(w Window) (Window, bool) {
	n := Window{Start: clampTime(w.Start), End: clampTime(w.End)}
	cut := n != w
	if n.End < n.Start {
		n.End = n.Start
	}
	if n.End-n.Start > MaxWindowMs { // both within ±2^61: no overflow
		n.Start, cut = n.End-MaxWindowMs, true
	}
	return n, cut
}

// Compute computes every figure of the window from the rows passed in. It reads nothing else
// and never fails: a row of the window that cannot be true is left out and counted in
// Report.Invalid; rows outside the window are not looked at.
func Compute(in Inputs) Report {
	var cut bool
	in.Window, cut = normalWindow(in.Window)
	rep := Report{Window: in.Window, WindowCut: cut}
	win := spans.Span{Start: in.Start, End: in.End}
	ownRaw := spans.Merge(in.Own)
	own := clampSpans(ownRaw, win)
	rows := validOutages(in, &rep)
	p := collectPing(in, own, openStarts(rows), &rep)
	p.fill(&rep)
	unmeasured := spans.Subtract(win, p.coveredSpans())
	excluded := spans.Merge(append(append(spans.Spans{}, own...), unmeasured...))
	tb := timeBase{win: win, own: own, ownRaw: ownRaw, excluded: excluded}
	computeOutages(rows, tb, p.firstAnswer, p.line.sent, &rep)
	computeSpeed(in, &rep)
	judgeVerdict(&rep, in.Ports)
	rep.Setup, rep.SetupChanged = setupPeriods(in.Setup, in.Window)
	return rep
}
