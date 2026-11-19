// Package spans holds the pure time-span helpers of the own-action windows
// (brief C-07 3.4.1, 3.4.3, 3.4.4): Merge, Subtract, Length, Contains and
// Compute. Times are Unix milliseconds; it has no dependencies, so M-02, R-01
// and R-04 share one implementation.
package spans

import (
	"math"
	"sort"
)

// Span is a time span in Unix milliseconds. Subtract and Length treat it as
// [Start, End); Contains treats it as closed, as Python's classification does
// (metrics.py@ad3758c:352).
type Span struct {
	Start int64
	End   int64
}

// Spans is a list of spans; results of this package are sorted and
// non-overlapping.
type Spans []Span

// valid reports whether a span has End >= Start.
func (s Span) valid() bool { return s.End >= s.Start }

// Merge returns the spans sorted and merged; spans that touch or overlap
// become one (merge_spans of metrics.py@ad3758c). Spans with End < Start are
// invalid input and dropped. The input is not modified.
func Merge(in []Span) Spans {
	sorted := make(Spans, 0, len(in))
	for _, s := range in {
		if s.valid() {
			sorted = append(sorted, s)
		}
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		return sorted[i].End < sorted[j].End
	})
	out := make(Spans, 0, len(sorted))
	for _, s := range sorted {
		last := len(out) - 1
		if last >= 0 && s.Start <= out[last].End {
			if s.End > out[last].End {
				out[last].End = s.End
			}
			continue
		}
		out = append(out, s)
	}
	return out
}

// Subtract returns the parts of span not covered by windows, in order, with
// empty parts left out (subtract_spans of metrics.py@ad3758c).
func Subtract(span Span, windows []Span) Spans {
	if !span.valid() {
		return Spans{}
	}
	parts := Spans{span}
	for _, w := range Merge(windows) {
		parts = cut(parts, w)
	}
	out := make(Spans, 0, len(parts))
	for _, p := range parts {
		if p.End > p.Start {
			out = append(out, p)
		}
	}
	return out
}

// cut removes window w from every part.
func cut(parts Spans, w Span) Spans {
	next := make(Spans, 0, len(parts)+1)
	for _, p := range parts {
		if w.End <= p.Start || w.Start >= p.End {
			next = append(next, p)
			continue
		}
		if p.Start < w.Start {
			next = append(next, Span{p.Start, w.Start})
		}
		if w.End < p.End {
			next = append(next, Span{w.End, p.End})
		}
	}
	return next
}

// Length returns the total length of the merged spans in milliseconds
// (merged_length of metrics.py@ad3758c), saturating at math.MaxInt64.
func Length(in []Span) int64 {
	var total int64
	for _, s := range Merge(in) {
		total = addSat(total, subSat(s.End, s.Start))
	}
	return total
}

// Contains reports whether ts lies in one of the spans, ends included
// (metrics.py@ad3758c:352: a <= start_ts <= b).
func Contains(in []Span, ts int64) bool {
	for _, s := range in {
		if s.valid() && s.Start <= ts && ts <= s.End {
			return true
		}
	}
	return false
}

// addSat returns a+b clamped to the int64 range.
func addSat(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

// subSat returns a-b clamped to the int64 range.
func subSat(a, b int64) int64 {
	if b == math.MinInt64 {
		if a >= 0 {
			return math.MaxInt64
		}
		return a - b
	}
	return addSat(a, -b)
}
