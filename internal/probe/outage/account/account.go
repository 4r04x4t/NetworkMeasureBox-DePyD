// Package account judges recorded outages for their readers (package M-02a, brief
// docs/briefs/M-02a.md M02A-R13; M-02's brief 3.7): pure functions over rows and windows, no
// store and no clock. It is a package of its own so that a reader (the reports) takes it
// without the detector, and the router daemon, which has no own-action records, does not link
// it. This round holds the own-window classification; effective ends and totals come with the
// stored rows (R-01, C-02).
package account

import "nmb/internal/ownaction/spans"

// MinLineMs is what must be left of an outage outside the box's own windows for it to stay the
// line's (MIN_ISP_OUTAGE_SEC of metrics.py@ad3758c:69).
const MinLineMs = 30_000

// Class is an outage against the box's own-action windows.
type Class struct {
	// Own: the outage is the box's own (listed apart, none of it counts against the line).
	Own bool
	// LineMs is the part that counts against the line, OwnMs the rest.
	LineMs, OwnMs int64
}

// Classify judges the outage [start, end) against the box's own windows (with their grace,
// not clamped to any report window; reaction windows are not passed). The outage is the box's
// own only when its real start lies in a window and less than MinLineMs is left outside
// (metrics.py@ad3758c:340-358; REQ-CL-0189, REQ-CL-0132, KF-0031, KF-0106); else the part
// outside the windows is the line's. The row itself is never changed by it.
func Classify(start, end int64, windows []spans.Span) Class {
	if end < start {
		return Class{}
	}
	line := spans.Length(spans.Subtract(spans.Span{Start: start, End: end}, windows))
	c := Class{LineMs: line, OwnMs: end - start - line}
	if c.OwnMs > 0 && spans.Contains(windows, start) && line < MinLineMs {
		c = Class{Own: true, OwnMs: end - start}
	}
	return c
}
