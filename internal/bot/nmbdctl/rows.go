package nmbdctl

import "nmb/internal/bot/watch"

// SpeedRow is what the bot reads of one speed test row (speedstore.Row; other members are
// ignored). A rate that was not measured stays nil.
type SpeedRow struct {
	ID       int64    `json:"id"`
	TS       int64    `json:"ts"` // wall milliseconds
	Trigger  string   `json:"trigger"`
	Status   string   `json:"status"`
	Engine   string   `json:"engine"`
	DownBps  *int64   `json:"down_bps"`
	UpBps    *int64   `json:"up_bps"`
	PingUs   *int64   `json:"ping_us"`
	JitterUs *int64   `json:"jitter_us"`
	LossPct  *float64 `json:"loss_pct"`
	// ServerName and ServerLoc are the row's server columns (package SRVLOC).
	ServerName string `json:"server_name"`
	ServerLoc  string `json:"server_location"`
}

type resultPage struct {
	Rows []SpeedRow `json:"rows"`
	More bool       `json:"more"`
}

// checked: every row's id grows above after, its codes have a code's form and its numbers are
// in range; a member that is not is dropped to nil or "". It gives the rows and the last id.
func (p resultPage) checked(after int64) ([]SpeedRow, int64, bool) {
	out := make([]SpeedRow, 0, len(p.Rows))
	for _, r := range p.Rows {
		if r.ID <= after || r.ID > maxSafe || r.TS < 0 || r.TS > maxSafe {
			return nil, after, false
		}
		after = r.ID
		r.Trigger, r.Status, r.Engine = codeOr(r.Trigger), codeOr(r.Status), codeOr(r.Engine)
		r.DownBps, r.UpBps, r.PingUs, r.JitterUs = bounded(r.DownBps), bounded(r.UpBps), bounded(r.PingUs), bounded(r.JitterUs)
		if r.LossPct != nil && (*r.LossPct < 0 || *r.LossPct > 100) {
			r.LossPct = nil
		}
		out = append(out, r)
	}
	return out, after, true
}

// OutageRow is what the bot reads of one outage row (outage.Row).
type OutageRow struct {
	ID         int64  `json:"id"`
	StartTS    int64  `json:"start_ts"` // wall milliseconds
	EndTS      int64  `json:"end_ts"`   // 0: open
	DurationMs int64  `json:"duration_ms"`
	Cause      string `json:"cause"`
	// Clock is "" when the wall clock was synchronised at the start ("unsynced" otherwise).
	Clock string `json:"clock"`
}

// TimeKnown reports whether the start time was taken with a synchronised clock.
func (r OutageRow) TimeKnown() bool { return r.Clock == "" }

type outagePage struct {
	Rows []OutageRow `json:"rows"`
	More bool        `json:"more"`
	Open *OutageRow  `json:"open"`
}

func checkOutages(rows []OutageRow, after int64) ([]OutageRow, int64, bool) {
	out := make([]OutageRow, 0, len(rows))
	for _, r := range rows {
		if r.ID <= after || !r.valid() || r.EndTS == 0 {
			return nil, after, false
		}
		after = r.ID
		r.Cause = codeOr(r.Cause)
		out = append(out, r)
	}
	return out, after, true
}

func checkOpen(o *OutageRow) (*OutageRow, bool) {
	if o == nil {
		return nil, true
	}
	if !o.valid() || o.EndTS != 0 {
		return nil, false
	}
	c := *o
	c.Cause = codeOr(c.Cause)
	return &c, true
}

func (r OutageRow) valid() bool {
	return r.StartTS >= 0 && r.StartTS <= maxSafe && r.EndTS >= 0 && r.EndTS <= maxSafe && r.DurationMs >= 0 &&
		r.DurationMs <= maxSafe && (r.EndTS == 0 || r.EndTS >= r.StartTS)
}

// Started is speed.run's answer.
type Started struct {
	JobID  int64 `json:"job_id"`
	Queued bool  `json:"queued"`
}

// Job is speed.job's answer, as the bot reads it.
type Job struct {
	ID      int64    `json:"job_id"`
	State   string   `json:"state"`
	Outcome string   `json:"outcome"`
	Reason  string   `json:"reason"`
	Rows    []JobRow `json:"rows"`
}

// JobRow is one row of a job.
type JobRow struct {
	Engine     string `json:"engine"`
	Status     string `json:"status"`
	ReasonCode string `json:"reason_code"`
	DownBps    *int64 `json:"down_bps"`
	UpBps      *int64 `json:"up_bps"`
	ServerName string `json:"server_name"`
	ServerLoc  string `json:"server_location"`
}

// maxJobRows bounds the rows of one job the bot reads.
const maxJobRows = 16

// JobDone is the state of a finished job.
const JobDone = "done"

func (j *Job) checked() bool {
	if !watch.Code(j.State) || len(j.Rows) > maxJobRows {
		return false
	}
	j.Outcome, j.Reason = codeOr(j.Outcome), codeOr(j.Reason)
	for i := range j.Rows {
		r := &j.Rows[i]
		r.Engine, r.Status, r.ReasonCode = codeOr(r.Engine), codeOr(r.Status), codeOr(r.ReasonCode)
		r.DownBps, r.UpBps = bounded(r.DownBps), bounded(r.UpBps)
	}
	return true
}

// codeOr keeps s when it has a code's form, else "".
func codeOr(s string) string {
	if len(s) <= maxCodeBytes && watch.Code(s) {
		return s
	}
	return ""
}

// bounded keeps a number from 0 to 2^53-1.
func bounded(p *int64) *int64 {
	if p == nil || *p < 0 || *p > maxSafe {
		return nil
	}
	return p
}
