//go:build !router

package runner

import (
	"context"
	"errors"

	"nmb/internal/ipc"
	"nmb/internal/speed/budget"
)

// VerbRunEngine is a run of one engine of the general build's set, or "all", for a caller that
// is not root (package S-11h: the Telegram bot's /test <engine>). It is admitted like a run from
// the web page (budget.OriginWeb: against every cap; a chat is weaker than root over ssh).
const VerbRunEngine = "speed.run_engine"

// VerbPaused lists the engines of the set in a refusal pause and when each pause ends (the
// bot's /status; the web page reads Runner.Paused in-process). It reads only.
const VerbPaused = "speed.paused"

// PausedAnswer is speed.paused's answer.
type PausedAnswer struct {
	Paused []EnginePause `json:"paused"`
}

// RunEngineArgs are speed.run_engine's arguments: engine "" is automated_engine.
type RunEngineArgs struct {
	Engine string `json:"engine,omitempty"`
}

// RefusedEngineMissing means the engine is not in this build's set.
const RefusedEngineMissing = "engine_missing"

// maxEngineBytes bounds an engine word.
const maxEngineBytes = 32

// Verbs serves the runner's verbs for callers (the root component only); speed.run_engine has
// the same callers (the wiring adds the bot to it).
func (r *Runner) Verbs(callers ipc.Callers) []ipc.Verb {
	specs := Specs(callers)
	return []ipc.Verb{
		{Spec: specs[0], Handle: r.handleRun},
		{Spec: specs[1], Handle: r.handleJob},
		{Spec: specs[2], Handle: r.handleStop},
		{Spec: ipc.Spec{Name: VerbRunEngine, Callers: callers, AnswerTimeout: AnswerTimeout}, Handle: r.handleRunEngine},
		{Spec: ipc.Spec{Name: VerbPaused, Callers: callers, AnswerTimeout: AnswerTimeout}, Handle: r.handlePaused},
	}
}

func (r *Runner) handleRunEngine(_ context.Context, req *ipc.Request) (any, error) {
	var a RunEngineArgs
	if len(req.Args) > 0 {
		if err := req.Decode(&a); err != nil {
			return nil, err
		}
	}
	if len(a.Engine) > maxEngineBytes {
		return nil, ipc.NewError(ipc.CodeInvalid, "engine too long")
	}
	id, queued, err := r.SubmitEngine(budget.OriginWeb, a.Engine)
	switch {
	case errors.Is(err, ErrEngineMissing):
		return nil, ipc.NewError(ipc.CodeRefused, "the engine is not in this build").WithReason(RefusedEngineMissing)
	case errors.Is(err, ErrNotConfigured):
		return nil, ipc.NewError(ipc.CodeRefused, "the engine is not configured").WithReason(RefusedNotConfigured)
	case errors.Is(err, ErrQueueFull):
		return nil, ipc.NewError(ipc.CodeBusy, "four jobs wait already").WithReason(RefusedQueueFull)
	case err != nil:
		return nil, ipc.NewError(ipc.CodeUnavailable, "the runner is stopped").WithReason(RefusedStopped)
	}
	return RunAnswer{JobID: id, Queued: queued}, nil
}

func (r *Runner) handlePaused(context.Context, *ipc.Request) (any, error) {
	return PausedAnswer{Paused: r.Paused()}, nil
}
