package runner

import (
	"context"

	"nmb/internal/clock"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// Job states and outcomes (codes of speed.job).
const (
	jobQueued  = "queued"
	jobRunning = "running"
	jobDone    = "done"

	outcomeOK      = "ok"      // every row ok
	outcomeError   = "error"   // a row failed
	outcomeSkipped = "skipped" // no run measured anything: skipped or aborted rows, or no row
)

// The runner's own reasons (M-04 3.6.4).
const (
	reasonBusy          speed.Reason = "busy"
	reasonShutdown      speed.Reason = "shutdown"
	reasonCycleDeadline speed.Reason = "cycle_deadline"
	reasonCycleTime     speed.Reason = "cycle_time"
	reasonLinkMissing   speed.Reason = "link_missing"
	reasonEngineError   speed.Reason = "engine_error"
	reasonNotConfigured              = speed.ReasonNotConfigured
	reasonCancelled                  = speed.ReasonCancelled
)

// cause is the cancel cause of a job's context: its reason code.
type cause struct{ reason speed.Reason }

func (c cause) Error() string { return "runner: " + string(c.reason) }

var (
	causeCancelled = cause{reasonCancelled}
	causeShutdown  = cause{reasonShutdown}
)

// causeOf is the reason of a cancelled context (cancelled when it carries no cause of ours).
func causeOf(ctx context.Context) speed.Reason {
	if c, ok := context.Cause(ctx).(cause); ok {
		return c.reason
	}
	return reasonCancelled
}

// RowSummary is one row of a job as speed.job answers it (brief M-04a D18).
type RowSummary struct {
	ID         int64  `json:"id,omitempty"`
	Engine     string `json:"engine"`
	ServerHost string `json:"server_host,omitempty"`
	// ServerName and ServerLocation are the row's cleaned server columns (package SRVLOC).
	ServerName     string `json:"server_name,omitempty"`
	ServerLocation string `json:"server_location,omitempty"`
	Status         string `json:"status"`
	ReasonCode     string `json:"reason_code,omitempty"`
	DownBps        *int64 `json:"down_bps,omitempty"`
	UpBps          *int64 `json:"up_bps,omitempty"`
	Stored         bool   `json:"stored"`
	CPULimited     *bool  `json:"cpu_limited,omitempty"`
	BytesUsed      *int64 `json:"counted_bytes,omitempty"`
}

// job is one run of the servers.
type job struct {
	id      int64
	origin  budget.Origin
	ctx     context.Context
	cancel  context.CancelCauseFunc
	state   string
	outcome string
	reason  speed.Reason
	gen     jobGeneral
	rows    []RowSummary
	cycleTS int64
	lockAt  clock.Mono
	// startedTS is the wall ms the job took the lock; 0: not started or the clock not synced.
	startedTS int64
	// engines counts the engine runs of the job (its own goroutine's; round 2, F3).
	engines int
	// setup is the box mode and link as the job started (package SETUPCOL); nil: not read.
	setup *Setup
}

// newJobLocked makes a job with the next id; r.mu is held.
func (r *Runner) newJobLocked(o budget.Origin) *job {
	r.nextID++
	ctx, cancel := context.WithCancelCause(r.ctx)
	j := &job{id: r.nextID, origin: o, ctx: ctx, cancel: cancel, state: jobQueued}
	r.jobs = append(r.jobs, j)
	r.trimJobsLocked()
	return j
}

// dropJobLocked forgets a job that was never accepted.
func (r *Runner) dropJobLocked(j *job) {
	j.cancel(nil)
	for i, o := range r.jobs {
		if o == j {
			r.jobs = append(r.jobs[:i], r.jobs[i+1:]...)
			return
		}
	}
}

// trimJobsLocked keeps the jobs that are not done and the newest keptJobs done ones.
func (r *Runner) trimJobsLocked() {
	done := 0
	for i := len(r.jobs) - 1; i >= 0; i-- {
		if r.jobs[i].state != jobDone {
			continue
		}
		if done++; done > keptJobs {
			r.jobs = append(r.jobs[:i], r.jobs[i+1:]...)
		}
	}
}

// Job is the job id as speed.job answers it (for the daemon's web actions); false: not known.
func (r *Runner) Job(id int64) (JobView, bool) { return r.jobOf(id) }

// jobOf finds a job by id.
func (r *Runner) jobOf(id int64) (JobView, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, j := range r.jobs {
		if j.id == id {
			return j.view(), true
		}
	}
	return JobView{}, false
}

// JobView is a job as speed.job answers it.
type JobView struct {
	ID      int64        `json:"job_id"`
	Class   string       `json:"class"`
	State   string       `json:"state"`
	Outcome string       `json:"outcome,omitempty"`
	Reason  string       `json:"reason,omitempty"`
	Rows    []RowSummary `json:"rows"`
	// StartedTS is when the job took the lock (wall ms); 0: not started yet or the clock was not
	// synced then (never a made-up time).
	StartedTS int64 `json:"started_ts,omitempty"`
}

func (j *job) view() JobView {
	v := JobView{ID: j.id, Class: classCode(j.origin), State: j.state, Rows: append([]RowSummary{}, j.rows...),
		StartedTS: j.startedTS}
	if j.state == jobDone {
		v.Outcome, v.Reason = j.outcome, string(j.reason)
	}
	return v
}

// classCode is the run class as a code (M-04 3: schedule, person).
func classCode(o budget.Origin) string {
	if o != budget.OriginScheduled {
		return "person" // a run from the web page is a person's (queued and waited for like one)
	}
	return "schedule"
}

// triggerOf is the row's trigger code (F-04b 3.4) and the engine's (brief M-04a D16).
func triggerOf(o budget.Origin) (string, speed.Trigger) {
	switch o {
	case budget.OriginPerson:
		return "manual", speed.TriggerPerson
	case budget.OriginWeb:
		return "web", speed.TriggerPerson
	}
	return "schedule", speed.TriggerScheduled
}

// setRunning marks the job running from now.
func (r *Runner) setRunning(j *job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j.state, j.lockAt, j.cycleTS = jobRunning, r.o.Clock.Mono(), r.o.Clock.Wall().UnixMilli()
	if r.sched.synced {
		j.startedTS = j.cycleTS
	}
}

// addRow records one row summary of a job and the status's last result.
func (r *Runner) addRow(j *job, s RowSummary, l lastResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j.rows = append(j.rows, s)
	if !r.sched.synced {
		l.ts = 0 // a wall time is shown only from a clock that is set
	}
	r.last = l
	values := []kv{{"job_id", j.id}, {"class", classCode(j.origin)}, {"status", s.Status}, {"stored", s.Stored}}
	if s.ReasonCode != "" {
		values = append(values, kv{"reason", s.ReasonCode})
	}
	r.logq.add(logLine{level: levelInfo, event: "speedtest_result", values: values})
}

// finish ends a job: its outcome from its rows when none is given.
func (r *Runner) finish(j *job, outcome string, reason speed.Reason) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j.state == jobDone {
		return
	}
	if outcome == "" {
		outcome = outcomeOf(j.rows)
	}
	j.state, j.outcome, j.reason = jobDone, outcome, reason
	j.cancel(nil)
	r.trimJobsLocked()
}

// outcomeOf: ok when every row is ok, error when one failed, skipped otherwise (or no row).
func outcomeOf(rows []RowSummary) string {
	out := outcomeSkipped
	for _, s := range rows {
		switch s.Status {
		case statusError:
			return outcomeError
		case statusOK:
			out = outcomeOK
		default:
			if out == outcomeOK {
				out = outcomeError
			}
		}
	}
	return out
}

// notRun ends a job that never reached its engine (a wait that timed out or was cancelled): one
// skipped row with the reason (M-04 3.6.2: one row per due engine).
func (r *Runner) notRun(j *job, reason speed.Reason) {
	r.mu.Lock()
	j.cycleTS = r.o.Clock.Wall().UnixMilli()
	r.mu.Unlock()
	r.skipRow(j, "", reason)
	r.finish(j, "", reason)
}
