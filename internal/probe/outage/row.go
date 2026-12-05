package outage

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
	// The lost probes of the deciding targets from the outage's start (of a target in a run at
	// the open: from that run's first loss) to before its end, in send order (decide.go; the answer
	// that ends the outage is applied only when those are all known), and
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
