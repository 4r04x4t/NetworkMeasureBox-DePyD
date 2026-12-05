package figures

import (
	"slices"

	"nmb/internal/ownaction/spans"
	"nmb/internal/probe/outage"
	"nmb/internal/report/figures/dec"
)

// Outage figures (metrics.py@ad3758c:22-49, 331-368).
const (
	minuteMs = 60_000
	// MinISPOutageMs: what is left of an outage outside the box's own windows; less is the box's
	// own outage (MIN_ISP_OUTAGE_SEC, REQ-CL-0132).
	MinISPOutageMs = 30_000
	causeDefault   = "Unreachable"
)

// Outage is one outage of the window.
type Outage struct {
	StartTS int64
	// EndTS: the stored end, or the end the data shows for an open row (ended by the next outage
	// or the first answered line minute) when it lies before the window's end.
	EndTS     Opt[int64]
	CountedMs int64 // inside the window, outside own windows and unmeasured time
	OwnMs     int64 // inside own windows
	Cause     string
	Own       bool
}

// Availability is the line's availability in the window (REQ-CL-0126, KF-0253).
type Availability struct {
	Pct          Opt[dec.Fixed] // 2 decimals; unknown without a line ping or counted time
	CountedMs    int64          // window minus own windows minus unmeasured time
	OutageMs     int64          // merged counted outage time
	OwnMs        int64          // own windows inside the window
	UnmeasuredMs int64          // no ping minute of a line target, outside own windows
}

// timeBase holds the window's spans every figure shares.
type timeBase struct {
	win      spans.Span
	own      spans.Spans // own windows clamped to the window
	ownRaw   spans.Spans // as passed in (the real start of an outage is judged against them)
	excluded spans.Spans // own windows and unmeasured time
}

func clampSpans(in spans.Spans, w spans.Span) spans.Spans {
	var out []spans.Span
	for _, s := range in {
		if s.End > w.Start && s.Start < w.End {
			out = append(out, spans.Span{Start: max(w.Start, s.Start), End: min(w.End, s.End)})
		}
	}
	return spans.Merge(out)
}

// effectiveEnds returns the end of each outage (sorted by start) as the data shows it; 0 is
// none. firstAnswer holds, per open row in order, the first answered line minute at or after
// its start (0 none).
func effectiveEnds(rows []outage.Row, firstAnswer []int64) []int64 {
	ends := make([]int64, len(rows))
	k := 0
	for i, r := range rows {
		if r.EndTS != 0 {
			ends[i] = r.EndTS
			continue
		}
		if i+1 < len(rows) {
			ends[i] = rows[i+1].StartTS
		}
		if a := firstAnswer[k]; a != 0 && (ends[i] == 0 || a < ends[i]) {
			ends[i] = a
		}
		k++
	}
	return ends
}

// openStarts lists the starts of the open rows, in the rows' (sorted) order.
func openStarts(rows []outage.Row) []int64 {
	var out []int64
	for _, r := range rows {
		if r.EndTS == 0 {
			out = append(out, r.StartTS)
		}
	}
	return out
}

// computeOutages classifies the outages and computes availability.
func computeOutages(rows []outage.Row, tb timeBase, firstAnswer []int64, lineSent int64, rep *Report) {
	ends := effectiveEnds(rows, firstAnswer)
	var counted []spans.Span
	for i, r := range rows {
		o, parts := classifyOutage(r, ends[i], tb)
		if o.Own {
			rep.OwnOutages = append(rep.OwnOutages, o)
			continue
		}
		counted = append(counted, parts...)
		rep.Outages = append(rep.Outages, o)
	}
	a := &rep.Availability
	a.OwnMs = spans.Length(tb.own)
	a.CountedMs = spans.Length(spans.Subtract(tb.win, tb.excluded))
	a.UnmeasuredMs = max(0, (tb.win.End-tb.win.Start)-a.CountedMs-a.OwnMs)
	a.OutageMs = min(spans.Length(spans.Merge(counted)), a.CountedMs)
	if lineSent > 0 && a.CountedMs > 0 {
		a.Pct = optFixed(dec.Ratio(dec.U64(a.CountedMs-a.OutageMs), dec.U64(a.CountedMs), pct, placesRatioPct))
	}
}

// validOutages keeps the rows that touch the window and can be true, sorted by start. A row
// that lies outside the window is not looked at (not counted as invalid).
func validOutages(in Inputs, rep *Report) []outage.Row {
	var rows []outage.Row
	for _, r := range in.Outages {
		if r.StartTS > in.End || (r.EndTS != 0 && r.EndTS < in.Start && r.StartTS < in.Start) {
			continue
		}
		if r.EndTS != 0 && r.EndTS < r.StartTS {
			rep.Invalid++
			continue
		}
		rows = append(rows, r)
	}
	slices.SortStableFunc(rows, func(a, b outage.Row) int { return cmpInt(a.StartTS, b.StartTS) })
	return rows
}

// classifyOutage returns the outage's figures and its counted parts.
func classifyOutage(r outage.Row, end int64, tb timeBase) (Outage, []spans.Span) {
	start := max(tb.win.Start, r.StartTS)
	stop := tb.win.End
	if end != 0 {
		stop = min(tb.win.End, end)
	}
	span := spans.Span{Start: start, End: max(start, stop)}
	ispMs := spans.Length(spans.Subtract(span, tb.own))
	o := Outage{StartTS: r.StartTS, Cause: r.Cause}
	if o.Cause == "" {
		o.Cause = causeDefault
	}
	if r.EndTS != 0 {
		o.EndTS = some(r.EndTS)
	} else if end != 0 && end < tb.win.End {
		o.EndTS = some(end)
	}
	o.OwnMs = (span.End - span.Start) - ispMs
	if r.Cause == outage.CausePortal { // a captive portal held the uplink: not the line's outage
		o.Own, o.OwnMs = true, span.End-span.Start
		return o, nil
	}
	if o.OwnMs > 0 && spans.Contains(tb.ownRaw, r.StartTS) && ispMs < MinISPOutageMs {
		o.Own, o.OwnMs = true, span.End-span.Start
		return o, nil
	}
	parts := spans.Subtract(span, tb.excluded)
	o.CountedMs = spans.Length(parts)
	return o, parts
}

func cmpInt(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
