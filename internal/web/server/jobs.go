//go:build !router

package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// Jobs (F-04e 4.13): work longer than a handler's 30 s, or work that must not run twice, is a
// job. Its store is the area's (M-04's lock for the measurements); the server reads it through
// the Jobs seam for GET /api/jobs/{id}, and an area's start route answers JobStarted (202 with
// Location). A job id is <kind>-<n>, n in 1..2^53-1 without a leading zero.

// Job states.
const (
	JobQueued    = "queued"
	JobRunning   = "running"
	JobStopping  = "stopping"
	JobDone      = "done"
	JobFailed    = "failed"
	JobCancelled = "cancelled"
)

// JobKinds are the kinds of F-04e 4.13.
func JobKinds() []string {
	return []string{"speed", "iperf", "trace", "ooni", "portcheck", "scan", "wifi_scan", "speed_servers_refresh",
		"iperf_servers_refresh", "gravity", "driver_install", "os_check", "os_upgrade", "update", "restore", "reset",
		"reboot", "snapshot", "bridge"}
}

func jobStates() []string {
	return []string{JobQueued, JobRunning, JobStopping, JobDone, JobFailed, JobCancelled}
}

// Job is one job as the answers show it. StartedTS, FinishedTS, Result and Error are absent
// until known (a store that does not know a start time leaves it absent, never invents one).
type Job struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	State      string          `json:"state"`
	StartedTS  *int64          `json:"started_ts,omitempty"`
	Route      string          `json:"route"`
	FinishedTS *int64          `json:"finished_ts,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      *Error          `json:"error,omitempty"`
}

// Jobs is the store the server reads; Job returns false for an id it does not hold.
type Jobs interface {
	Job(id string) (Job, bool)
}

// ValidJobID checks the id grammar.
func ValidJobID(id string) bool {
	kind, num, ok := cutLast(id, '-')
	if !ok || !slices.Contains(JobKinds(), kind) || len(num) == 0 || len(num) > 16 || num[0] == '0' {
		return false
	}
	for i := 0; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return false
		}
	}
	n, err := strconv.ParseUint(num, 10, 64)
	return err == nil && n <= maxEventID
}

func cutLast(s string, sep byte) (string, string, bool) {
	i := strings.LastIndexByte(s, sep)
	if i < 0 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

// valid: a job the store gave is one the answers may show.
func (j Job) valid() bool {
	kind, _, _ := cutLast(j.ID, '-')
	return ValidJobID(j.ID) && kind == j.Kind && slices.Contains(jobStates(), j.State) && j.Route != ""
}

// JobStarted is the answer of a route that started j: 202 {"job": j} with Location. A job
// that is not queued or running, or with a wrong id, is a fault of the box (500).
func JobStarted(j Job) Answer {
	if !j.valid() || (j.State != JobQueued && j.State != JobRunning) {
		return Answer{Err: errCode(CodeInternal, "the job is not a started job")}
	}
	return Answer{Status: http.StatusAccepted, Body: jobBody{j}, location: "/api/jobs/" + j.ID}
}

type jobBody struct {
	Job Job `json:"job"`
}

func (s *Server) jobsRoute() Route {
	return Route{ID: "jobs.get", Method: http.MethodGet, Pattern: "/api/jobs/{id}", Role: RoleOwner, Rate: RateRead,
		Handler: s.serveJob}
}

func (s *Server) serveJob(r *Request) Answer {
	id := r.Path["id"]
	if !ValidJobID(id) {
		return Answer{Err: issuesError([]Issue{{Field: "id", Code: CodePattern}})}
	}
	if s.cfg.Jobs == nil {
		return Answer{Err: errCode(CodeNotFound, "no such job")}
	}
	j, ok := s.cfg.Jobs.Job(id)
	switch {
	case !ok:
		return Answer{Err: errCode(CodeNotFound, "no such job")}
	case j.ID != id || !j.valid():
		return Answer{Err: errCode(CodeInternal, "the job store gave a job that is not one")}
	}
	return Answer{Body: jobBody{j}}
}
