//go:build !router

// Package selftest is the guided self test's web area (GAPS6 item 4, brief P-17), owner only:
// GET /api/selftest gives every scenario's dry run and the run's state; POST /api/selftest/start
// starts one after the password is checked again (it changes the network mode); /answer is the
// person's answer to the waiting step; /abort ends the run. The run lives in nmbd, not in the
// request: a lost page or session changes nothing, and nmb-netd restores the mode within 45 min.
package selftest

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"nmb/internal/selftest/scenario"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Routes.
const (
	RouteView   = "selftest.view"
	RouteStart  = "selftest.start"
	RouteAnswer = "selftest.answer"
	RouteAbort  = "selftest.abort"
	base        = "/api/selftest"
	maxBody     = 1024
	maxPassword = 256
	auditEvent  = "web_selftest_scenario"
)

// Runner is the daemon's one scenario runner.
type Runner interface {
	Plan(ctx context.Context, id string) (scenario.Scenario, []scenario.Result, error)
	Start(ctx context.Context, id string) (scenario.State, error)
	Answer(a string) error
	Abort() error
	Status() scenario.State
}

// Registrar takes the routes.
type Registrar interface{ Register(server.Route) error }

// Area is the routes over a runner; Audit records the owner's changes (nil: none).
type Area struct {
	run   Runner
	audit func(event string, names []string)
	mu    sync.Mutex // one password check at a time
}

// New makes the area.
func New(run Runner, audit func(event string, names []string)) (*Area, error) {
	if run == nil {
		return nil, errors.New("selftest area: a runner is needed")
	}
	return &Area{run: run, audit: audit}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	ids := func() []string {
		var out []string
		for _, s := range scenario.All() {
			out = append(out, s.ID)
		}
		return out
	}()
	for _, rt := range []server.Route{
		{ID: RouteView, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.view},
		{ID: RouteStart, Method: http.MethodPost, Pattern: base + "/start", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "id", Kind: server.KindEnum, Required: true, Enum: ids},
				{Name: "password", Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}, Handler: a.start},
		{ID: RouteAnswer, Method: http.MethodPost, Pattern: base + "/answer", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "answer", Kind: server.KindEnum, Required: true,
				Enum: []string{scenario.AnswerDone, scenario.AnswerFailed, scenario.AnswerSkip}}}, Handler: a.answer},
		{ID: RouteAbort, Method: http.MethodPost, Pattern: base + "/abort", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Handler: a.abort},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// plan is one scenario's dry run as the page shows it.
type plan struct {
	ID        string            `json:"id"`
	Steps     []scenario.Step   `json:"steps"`
	Preflight []scenario.Result `json:"preflight"`
	Ready     bool              `json:"ready"`
}

type viewBody struct {
	Scenarios []plan         `json:"scenarios"`
	State     scenario.State `json:"state"`
	WatchdogS int            `json:"watchdog_s"`
}

func (a *Area) view(r *server.Request) server.Answer {
	ctx, cancel := context.WithTimeout(r.Ctx, 10*time.Second)
	defer cancel()
	out := viewBody{State: a.run.Status(), WatchdogS: int(scenario.Watchdog / time.Second)}
	for _, s := range scenario.All() {
		sc, pre, err := a.run.Plan(ctx, s.ID)
		p := plan{ID: sc.ID, Steps: sc.Steps, Preflight: pre, Ready: err == nil}
		for _, x := range pre {
			p.Ready = p.Ready && x.Verdict != scenario.Fail
		}
		out.Scenarios = append(out.Scenarios, p)
	}
	return server.Answer{Body: out}
}

func (a *Area) start(r *server.Request) server.Answer {
	pw := []byte(r.Body.Str("password"))
	defer clear(pw)
	if !a.mu.TryLock() {
		return refuse(server.CodeRateLimited, "another start is being checked")
	}
	defer a.mu.Unlock()
	if e := loginRefusal(r.Confirm(pw)); e != nil {
		return server.Answer{Err: e}
	}
	id := r.Body.Str("id")
	st, err := a.run.Start(r.Ctx, id)
	switch {
	case errors.Is(err, scenario.ErrBusy):
		return refuse("busy", err.Error())
	case err != nil:
		return refuse(server.CodeUnavailable, "the network daemon does not answer")
	}
	if a.audit != nil {
		a.audit(auditEvent, []string{RouteStart, id, st.ChangeID})
	}
	return server.Answer{Body: st}
}

func (a *Area) answer(r *server.Request) server.Answer {
	if err := a.run.Answer(r.Body.Str("answer")); err != nil {
		return refuse("not_waiting", err.Error())
	}
	return server.Answer{Body: a.run.Status()}
}

func (a *Area) abort(*server.Request) server.Answer {
	if err := a.run.Abort(); err != nil {
		return refuse("not_running", err.Error())
	}
	if a.audit != nil {
		a.audit(auditEvent, []string{RouteAbort})
	}
	return server.Answer{Body: a.run.Status()}
}

func refuse(code, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail}}
}

func loginRefusal(ans lite.LoginAnswer) *server.Error {
	switch ans.Result {
	case lite.LoginOK:
		return nil
	case lite.LoginLocked:
		return &server.Error{Code: server.CodeLoginLocked, Detail: "too many failed logins", RetryAfterS: seconds(ans.Retry)}
	case lite.LoginBusy:
		return &server.Error{Code: server.CodeRateLimited, Detail: "another password is being checked", RetryAfterS: seconds(ans.Retry)}
	case lite.LoginNoSession:
		return &server.Error{Code: server.CodeSessionExpired, Detail: "the session has ended"}
	case lite.LoginFailed:
		return &server.Error{Code: server.CodeBadCredentials, Detail: "the current password is wrong"}
	}
	return &server.Error{Code: server.CodeUnavailable, Detail: "the password could not be checked"}
}

func seconds(d time.Duration) int64 { return max(int64((d+time.Second-1)/time.Second), 1) }
