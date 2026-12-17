//go:build !router

package speed

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	"nmb/internal/web/server"
)

// The page's limits (RT-WEB-2 webactions.go D8), kept on top of rate class a, global for the
// box: starts at least testGap apart and at most testsPerHour an hour (a start the runner
// refuses counts like one it takes), a stop at most once in stopGap.
const (
	testGap      = 60 * time.Second
	testsPerHour = 6
	stopGap      = 5 * time.Second
	actionWindow = time.Hour
	ownKept      = 4 // the stop cancels the last tests the page started, never another one
)

// window is a limit on the monotonic clock: at least gap between events, at most most in span.
type window struct {
	gap, span time.Duration
	most      int
	at        []time.Duration // counted events of the last span, oldest first
}

func newWindow(gap, span time.Duration, most int) window {
	return window{gap: gap, span: span, most: most}
}

// wait is how long until an event may be counted (0 or less: now).
func (w *window) wait(now time.Duration) time.Duration {
	for len(w.at) > 0 && now-w.at[0] >= w.span {
		w.at = w.at[1:]
	}
	n := len(w.at)
	if n == 0 {
		return 0
	}
	wait := w.gap - (now - w.at[n-1])
	if n >= w.most {
		wait = max(wait, w.span-(now-w.at[0]))
	}
	return wait
}

func (w *window) add(now time.Duration) { w.at = append(w.at, now) }

// rateLimited is 429 with the whole seconds to wait.
func rateLimited(wait time.Duration) server.Answer {
	secs := int64((wait + time.Second - 1) / time.Second)
	return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "the area's limit", RetryAfterS: max(secs, 1)}}
}

// serveRun is speed.run. Input is checked first (a refusal starts nothing and counts nothing),
// then, under the area's lock, the page's job, the limit and the runner's lock or queue place:
// so of two starts at one instant one is taken and the other is busy (KF-0387, T-JOB-1).
func (a *Area) serveRun(r *server.Request) server.Answer {
	engine, ans, bad := a.runInput(r)
	if bad {
		return ans
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if id, busy := a.busyLocked(); busy {
		return busyAnswer(id)
	}
	now := a.d.Clock.Mono().Sub(a.base)
	if wait := a.tests.wait(now); wait > 0 {
		return rateLimited(wait)
	}
	id, waits, err := a.d.Runner.SubmitEngine(budget.OriginWeb, engine)
	if err != nil {
		return a.submitRefused(err) // a refused start does not count (orchestrator, fix round)
	}
	a.tests.add(now)
	a.rememberLocked(id)
	j := server.Job{ID: jobID(id), Kind: jobKind, State: server.JobRunning, Route: RouteRun}
	if v, ok := a.d.Runner.Job(id); ok {
		j = jobOf(v, false)
	}
	if waits || j.State != server.JobRunning {
		j.State = server.JobQueued
	}
	return server.JobStarted(j)
}

// runInput checks the members speed.run takes (KF-0489, KF-0062) and gives the engine to run:
// an engine that is not in the runner's set (package M-04c R6) is 501, never another engine;
// an Ookla server id is not allowed (this build has no Ookla); a named interface is 501 until
// the runner binds per request.
func (a *Area) runInput(r *server.Request) (string, server.Answer, bool) {
	engine := a.d.Engine()
	if r.Body.Has("engine") {
		engine = r.Body.Str("engine")
	}
	if engine != engineAll && !slices.Contains(a.d.Runner.Engines(), engine) {
		return "", refuse("not_supported", "", "the engine is not on this build", map[string]any{"engine": safeCode(engine)}), true
	}
	if r.Body.Has("server_id") {
		return "", refuse(server.CodeNotAllowed, "server_id", "the iPerf3 server is a setting", nil), true
	}
	if r.Body.Has("interface") && r.Body.Str("interface") != ifaceAuto {
		return "", refuse("not_supported", "", "no per-request interface yet", map[string]any{"reason": "bind"}), true
	}
	return engine, server.Answer{}, false
}

// busyLocked: a job the page started that is not done, else a person's job that runs.
func (a *Area) busyLocked() (int64, bool) {
	for _, id := range a.own {
		if v, ok := a.d.Runner.Job(id); id != 0 && ok && v.State != jobDoneState {
			return id, true
		}
	}
	st := a.d.Runner.Status()
	if v, ok := a.d.Runner.Job(st.JobID); st.Running && ok && v.Class != classSchedule && v.State != jobDoneState {
		return st.JobID, true
	}
	return 0, false
}

func busyAnswer(id int64) server.Answer {
	params := map[string]any{}
	if id > 0 {
		params["job"] = jobID(id)
	}
	return server.Answer{Err: &server.Error{Code: "busy", Detail: "a speed test runs or waits", Params: params}}
}

// submitRefused maps the runner's refusals (brief 4.2).
func (a *Area) submitRefused(err error) server.Answer {
	switch {
	case errors.Is(err, runner.ErrNotConfigured):
		return server.Answer{Err: &server.Error{Code: server.CodeNotConfigured, Detail: "no iPerf3 server is set"}}
	case errors.Is(err, runner.ErrEngineMissing):
		return refuse("not_supported", "", "the engine is not on this build", nil)
	case errors.Is(err, runner.ErrQueueFull):
		return busyAnswer(a.namedBusyLocked())
	case errors.Is(err, runner.ErrClosed):
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the runner is stopped"}}
	}
	return server.Answer{Err: &server.Error{Code: server.CodeInternal, Detail: "the runner refused the start"}}
}

// namedBusyLocked is the running job's id when it is the page's own or a person's (0: not
// named; a scheduled job is not the person's to wait on by name; orchestrator, fix round).
func (a *Area) namedBusyLocked() int64 {
	st := a.d.Runner.Status()
	if !st.Running || st.JobID <= 0 {
		return 0
	}
	for _, id := range a.own {
		if id == st.JobID {
			return id
		}
	}
	if v, ok := a.d.Runner.Job(st.JobID); ok && v.Class != classSchedule {
		return st.JobID
	}
	return 0
}

// rememberLocked puts id first in the page's jobs.
func (a *Area) rememberLocked(id int64) {
	copy(a.own[1:], a.own[:ownKept-1])
	a.own[0] = id
	a.ownAt = a.d.Clock.Mono()
}

// stopBody is speed.stop's 200 answer.
type stopBody struct {
	Running   bool  `json:"running"`
	Stoppable *bool `json:"stoppable,omitempty"`
}

// serveStop is speed.stop: it cancels the page's jobs that are not done (never a scheduled
// one, S02-R09) and tells what it did (KF-0237).
func (a *Area) serveStop(*server.Request) server.Answer {
	a.mu.Lock()
	now := a.d.Clock.Mono().Sub(a.base)
	if wait := a.stops.wait(now); wait > 0 {
		a.mu.Unlock()
		return rateLimited(wait)
	}
	a.stops.add(now)
	var newest int64
	for _, id := range a.own {
		if id == 0 {
			continue
		}
		if got := a.d.Runner.Stop(id); len(got) > 0 {
			a.stopAsked.add(id)
			if newest == 0 {
				newest = id
			}
		}
	}
	a.mu.Unlock()
	if newest != 0 {
		if j, ok := a.Job(jobID(newest)); ok {
			if j.State != server.JobCancelled && j.State != server.JobDone && j.State != server.JobFailed {
				j.State = server.JobStopping
			}
			return server.Answer{Status: http.StatusAccepted, Body: map[string]server.Job{"job": j}}
		}
	}
	if st := a.d.Runner.Status(); st.Running {
		f := false
		return server.Answer{Body: stopBody{Running: true, Stoppable: &f}}
	}
	return server.Answer{Body: stopBody{Running: false}}
}

// serveExperimentalStop force-stops any running or queued speedtest job (including scheduled).
func (a *Area) serveExperimentalStop(*server.Request) server.Answer {
	a.mu.Lock()
	now := a.d.Clock.Mono().Sub(a.base)
	if wait := a.stops.wait(now); wait > 0 {
		a.mu.Unlock()
		return rateLimited(wait)
	}
	a.stops.add(now)
	a.mu.Unlock()
	stopped := a.d.Runner.Stop(0)
	if stopped == nil {
		stopped = []int64{}
	}
	return server.Answer{Body: map[string]any{
		"stopped": stopped,
		"count":   len(stopped),
		"running": a.d.Runner.Status().Running,
	}}
}

// safeCode echoes a code only when it is one of the enum (the input was checked; the setting
// may hold anything).
func safeCode(s string) string {
	for _, e := range engines() {
		if s == e {
			return s
		}
	}
	return "unknown"
}
