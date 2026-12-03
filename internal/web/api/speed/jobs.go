//go:build !router

package speed

import (
	"encoding/json"
	"strconv"
	"strings"

	"nmb/internal/speed/runner"
	"nmb/internal/web/server"
)

// Jobs of kind speed (F-04e 4.13) over the runner's jobs: id speed-<runner id>. The runner
// keeps its jobs (those not done and the newest done ones); one it no longer has is 404.

const (
	jobKind       = "speed"
	jobPrefix     = jobKind + "-"
	jobDoneState  = "done"
	jobQueueState = "queued"
	classSchedule = "schedule"
	outcomeOK     = "ok"
	reasonCancel  = "cancelled"
	maxJobTimes   = 64
	errKeyPrefix  = "api.error.speed."
)

// jobTimes are the facts the runner does not keep: when a job was first seen (wall ms) and
// whether a stop was asked for it. Bounded to the newest maxJobTimes ids; the area's mu.
type jobTimes struct {
	started  map[int64]int64
	stopping map[int64]bool
	order    []int64
}

func newJobTimes() jobTimes {
	return jobTimes{started: map[int64]int64{}, stopping: map[int64]bool{}}
}

// note records id's start at ts once, dropping the oldest id past the bound.
func (t *jobTimes) note(id, ts int64) {
	if _, ok := t.started[id]; ok {
		return
	}
	t.started[id] = ts
	t.order = append(t.order, id)
	if len(t.order) > maxJobTimes {
		old := t.order[0]
		t.order = t.order[1:]
		delete(t.started, old)
		delete(t.stopping, old)
	}
}

func jobID(id int64) string { return jobPrefix + strconv.FormatInt(id, 10) }

// parseJobID is the runner id of a speed job id (false: another kind or not one).
func parseJobID(id string) (int64, bool) {
	num, ok := strings.CutPrefix(id, jobPrefix)
	if !ok || !server.ValidJobID(id) {
		return 0, false
	}
	n, err := strconv.ParseInt(num, 10, 64)
	return n, err == nil
}

// Job implements server.Jobs for kind speed.
func (a *Area) Job(id string) (server.Job, bool) {
	n, ok := parseJobID(id)
	if !ok {
		return server.Job{}, false
	}
	v, ok := a.d.Runner.Job(n)
	if !ok {
		return server.Job{}, false
	}
	a.mu.Lock()
	a.jobsAt.note(n, a.d.Clock.Wall().UnixMilli()) // a job the page did not start: first seen now
	started, stopping := a.jobsAt.started[n], a.jobsAt.stopping[n]
	a.mu.Unlock()
	return jobOf(v, started, stopping), true
}

// jobOf maps a runner job to a 4.13 job (S02-R10): queued and running as they are (stopping
// once a stop was asked), done by outcome: ok is done, a cancel is cancelled, the rest failed
// with the runner's reason code.
func jobOf(v runner.JobView, started int64, stopping bool) server.Job {
	j := server.Job{ID: jobID(v.ID), Kind: jobKind, StartedTS: started, Route: RouteRun}
	switch {
	case v.State == jobQueueState && !stopping:
		j.State = server.JobQueued
	case v.State != jobDoneState && stopping:
		j.State = server.JobStopping
	case v.State != jobDoneState:
		j.State = server.JobRunning
	case v.Outcome == outcomeOK:
		j.State = server.JobDone
	case v.Reason == reasonCancel:
		j.State = server.JobCancelled
	default:
		j.State = server.JobFailed
		code := failCode(v)
		j.Error = &server.Error{Code: code, Key: errKeyPrefix + code, Detail: "the speed test failed"}
	}
	if v.State == jobDoneState {
		j.Result = resultOf(v)
	}
	return j
}

// failCode is the job's reason, else the first failed row's, else its outcome; a code only.
func failCode(v runner.JobView) string {
	code := v.Reason
	for _, r := range v.Rows {
		if code == "" && r.ReasonCode != "" {
			code = r.ReasonCode
		}
	}
	if code == "" {
		code = v.Outcome
	}
	if !codeOK(code) {
		return "unknown"
	}
	return code
}

// codeOK: a code of [a-z0-9_], 1..64 bytes.
func codeOK(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// resultOf is {rows: [ids of the stored rows]}.
func resultOf(v runner.JobView) json.RawMessage {
	ids := []int64{}
	for _, r := range v.Rows {
		if r.Stored && r.ID > 0 {
			ids = append(ids, r.ID)
		}
	}
	b, _ := json.Marshal(struct {
		Rows []int64 `json:"rows"`
	}{ids})
	return b
}
