//go:build !router

package selftest

import (
	"context"
	"testing"

	"nmb/internal/selftest/scenario"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

type rec struct{ got map[string]server.Route }

func (r *rec) Register(rt server.Route) error { r.got[rt.ID] = rt; return nil }

type fakeRunner struct{ started string }

func (f *fakeRunner) Plan(_ context.Context, id string) (scenario.Scenario, []scenario.Result, error) {
	sc, _ := scenario.Find(id)
	return sc, []scenario.Result{{Step: "preflight", Check: "x", Verdict: scenario.Fail}}, nil
}
func (f *fakeRunner) Start(_ context.Context, id string) (scenario.State, error) {
	f.started = id
	return scenario.State{Phase: scenario.PhaseRunning, Scenario: id}, nil
}
func (f *fakeRunner) Answer(string) error    { return scenario.ErrNotWaiting }
func (f *fakeRunner) Abort() error           { return nil }
func (f *fakeRunner) Status() scenario.State { return scenario.State{Phase: scenario.PhaseIdle} }

func TestRoutesOwnerOnlyAndStartNeedsPassword(t *testing.T) {
	f := &fakeRunner{}
	a, err := New(f, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &rec{got: map[string]server.Route{}}
	if err := a.Register(r); err != nil || len(r.got) != 4 {
		t.Fatalf("%v %d", err, len(r.got))
	}
	for id, rt := range r.got {
		if rt.Role != server.RoleOwner {
			t.Errorf("%s is not owner only", id)
		}
	}
	body := r.got[RouteView].Handler(&server.Request{Ctx: context.Background()}).Body.(viewBody)
	if len(body.Scenarios) != 3 || body.Scenarios[0].Ready || body.WatchdogS != 2700 {
		t.Fatalf("%+v", body)
	}
	if _, err := New(nil, nil); err == nil {
		t.Fatal("no runner taken")
	}
	for _, c := range []struct {
		ans  lite.LoginAnswer
		code string
	}{{lite.LoginAnswer{Result: lite.LoginFailed}, server.CodeBadCredentials}, {lite.LoginAnswer{Result: lite.LoginNoSession}, server.CodeSessionExpired}} {
		if e := loginRefusal(c.ans); e == nil || e.Code != c.code {
			t.Errorf("%+v: %+v", c.ans, e)
		}
	}
	if loginRefusal(lite.LoginAnswer{Result: lite.LoginOK}) != nil {
		t.Fatal("ok refused")
	}
}
