package outage

import "nmb/internal/ownaction/spans"

// ListHeader is the first line of an outage list file (docs/cli/nmbd.md, "Outage files"); every
// other line is one Row as JSON. A later format gets a new header.
const ListHeader = "#nmb-outages/1"

// Row is one outage: as the list file's line, as a row of the verb's answer and as what
// "nmbd --outages" prints. Times are Unix milliseconds of the wall clock at the start;
// end_ts is start_ts + duration_ms (one time frame, the duration measured on duration_src).
// An open outage has no end_ts, duration_ms and duration_src. A member that does not apply is
// left out, never 0.
type Row struct {
	// ID numbers the rows of one run of the daemon (the verb's paging); not in the list file.
	ID          int64  `json:"id,omitempty"`
	StartTS     int64  `json:"start_ts"`
	EndTS       int64  `json:"end_ts,omitempty"`
	DurationMs  int64  `json:"duration_ms,omitempty"`
	DurationSrc string `json:"duration_src,omitempty"`
	Cause       string `json:"cause"`
	// The lost probes of the deciding targets' runs that made the outage, to its end, and
	// their due requests that were not measured meanwhile. lost_timeout 0 with lost_unsendable
	// above 0 says that nothing left the box.
	LostTimeout    int64 `json:"lost_timeout"`
	LostUnsendable int64 `json:"lost_unsendable"`
	NotMeasured    int64 `json:"not_measured,omitempty"`
	// End: "" an answer ended it; EndProbeStopped.
	End string `json:"end,omitempty"`
	// Resumed: carried over a restart of the probe.
	Resumed bool `json:"resumed,omitempty"`
	// ClockStep: the wall clock stepped while it was open (the row is not changed by it).
	ClockStep bool `json:"clock_step,omitempty"`
	// Clock: ClockUnsynced when the wall clock was not synchronised at the start.
	Clock string `json:"clock,omitempty"`
}

// MinLineMs: what must be left of an outage outside the box's own windows for it to stay the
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
