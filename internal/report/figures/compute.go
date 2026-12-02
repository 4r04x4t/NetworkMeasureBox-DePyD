package figures

import (
	"slices"

	"nmb/internal/ownaction/spans"
)

// minuteSpans joins minute starts into sorted, merged spans of whole minutes.
func minuteSpans(starts []int64) spans.Spans {
	slices.Sort(starts)
	var out spans.Spans
	for _, ts := range starts {
		last := len(out) - 1
		if last >= 0 && ts <= out[last].End {
			out[last].End = max(out[last].End, ts+minuteMs)
			continue
		}
		out = append(out, spans.Span{Start: ts, End: ts + minuteMs})
	}
	return out
}

// Compute computes every figure of the window from the rows passed in. It reads nothing else
// and never fails: a row that cannot be true is left out and counted in Report.Invalid.
func Compute(in Inputs) Report {
	rep := Report{Window: in.Window}
	if in.End < in.Start {
		in.End = in.Start
	}
	win := spans.Span{Start: in.Start, End: in.End}
	own := clampSpans(spans.Merge(in.Own), win)
	p := collectPing(in, own, &rep)
	p.fill(in, &rep)
	covered := minuteSpans(p.coveredLineMinute)
	unmeasured := spans.Subtract(win, covered)
	excluded := spans.Merge(append(append(spans.Spans{}, own...), unmeasured...))
	tb := timeBase{win: win, own: own, ownRaw: spans.Merge(in.Own), excluded: excluded}
	computeOutages(in, tb, p.lineAnswered, p.line.sent, &rep)
	computeSpeed(in, &rep)
	judgeVerdict(&rep, in.Ports)
	rep.Setup, rep.SetupChanged = setupPeriods(in.Setup, in.Window)
	return rep
}
