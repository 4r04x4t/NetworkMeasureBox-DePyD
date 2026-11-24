package runner

import (
	"context"
	"errors"
	"time"

	"nmb/internal/ipc"
)

// The verbs of the runner (brief M-04a R4, R6, D18; M-04 4.2).
const (
	VerbRun  = "speed.run"
	VerbJob  = "speed.job"
	VerbStop = "speed.stop"
)

// RunAnswer is speed.run's answer.
type RunAnswer struct {
	JobID  int64 `json:"job_id"`
	Queued bool  `json:"queued"`
}

// JobArgs are speed.job's arguments.
type JobArgs struct {
	JobID int64 `json:"job_id"`
}

// StopArgs are speed.stop's arguments: job_id 0 or absent stops the running and the waiting jobs.
type StopArgs struct {
	JobID int64 `json:"job_id,omitempty"`
}

// StopAnswer is speed.stop's answer.
type StopAnswer struct {
	State   string  `json:"state"` // stopping, or idle when nothing was running or waiting
	Stopped []int64 `json:"stopped"`
}

// Refusal reasons of speed.run (params.reason).
const (
	RefusedNotConfigured = "not_configured"
	RefusedQueueFull     = "busy"
	RefusedStopped       = "stopped"
	refusedUnknownJob    = "unknown_job"
)

// AnswerTimeout is the answer limit of the three verbs (round 2, M3): their work is a few locks
// and a read of the settings, but an emulated or busy router can take seconds for it; the
// transport's default of 2 s made a run that was accepted look unreachable.
const AnswerTimeout = 15 * time.Second

// Specs are the verbs' rows for callers, as a client and the server both need them.
func Specs(callers ipc.Callers) []ipc.Spec {
	return []ipc.Spec{
		{Name: VerbRun, Callers: callers, AnswerTimeout: AnswerTimeout},
		{Name: VerbJob, Callers: callers, AnswerTimeout: AnswerTimeout},
		{Name: VerbStop, Callers: callers, AnswerTimeout: AnswerTimeout},
	}
}

// maxJobID bounds an id a caller may name.
const maxJobID = 1 << 53

// Verbs serves the runner's verbs for callers (the root component only).
func (r *Runner) Verbs(callers ipc.Callers) []ipc.Verb {
	specs := Specs(callers)
	return []ipc.Verb{
		{Spec: specs[0], Handle: r.handleRun},
		{Spec: specs[1], Handle: r.handleJob},
		{Spec: specs[2], Handle: r.handleStop},
	}
}

func (r *Runner) handleRun(_ context.Context, req *ipc.Request) (any, error) {
	var a struct{}
	if len(req.Args) > 0 {
		if err := req.Decode(&a); err != nil {
			return nil, err
		}
	}
	id, queued, err := r.Submit()
	switch {
	case errors.Is(err, ErrNotConfigured):
		return nil, ipc.NewError(ipc.CodeRefused, "no iPerf3 server is configured").WithReason(RefusedNotConfigured)
	case errors.Is(err, ErrQueueFull):
		return nil, ipc.NewError(ipc.CodeBusy, "four jobs wait already").WithReason(RefusedQueueFull)
	case err != nil:
		return nil, ipc.NewError(ipc.CodeUnavailable, "the runner is stopped").WithReason(RefusedStopped)
	}
	return RunAnswer{JobID: id, Queued: queued}, nil
}

func (r *Runner) handleJob(_ context.Context, req *ipc.Request) (any, error) {
	var a JobArgs
	if err := req.Decode(&a); err != nil {
		return nil, err
	}
	if a.JobID < 1 || a.JobID > maxJobID {
		return nil, ipc.NewError(ipc.CodeInvalid, "job_id out of range")
	}
	v, ok := r.jobOf(a.JobID)
	if !ok {
		return nil, ipc.NewError(ipc.CodeInvalid, "no such job").WithReason(refusedUnknownJob)
	}
	return v, nil
}

func (r *Runner) handleStop(_ context.Context, req *ipc.Request) (any, error) {
	var a StopArgs
	if len(req.Args) > 0 {
		if err := req.Decode(&a); err != nil {
			return nil, err
		}
	}
	if a.JobID < 0 || a.JobID > maxJobID {
		return nil, ipc.NewError(ipc.CodeInvalid, "job_id out of range")
	}
	ids := r.Stop(a.JobID)
	ans := StopAnswer{State: "idle", Stopped: ids}
	if len(ids) > 0 {
		ans.State = "stopping"
	}
	if ans.Stopped == nil {
		ans.Stopped = []int64{}
	}
	return ans, nil
}
