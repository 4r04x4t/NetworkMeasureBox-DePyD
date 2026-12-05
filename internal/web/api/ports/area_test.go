//go:build !router

package ports

import (
	"context"
	"net/http"
	"testing"

	"nmb/internal/portcheck"
	"nmb/internal/testbed/host"
	"nmb/internal/web/server"
)

func TestMain(m *testing.M) { host.Main(m) }

type rec struct{ got map[string]server.Route }

func (r *rec) Register(rt server.Route) error { r.got[rt.ID] = rt; return nil }

type svc struct {
	startErr, stopErr error
	cur               portcheck.Snapshot
	has               bool
}

func (s *svc) Start() (portcheck.Snapshot, error)      { return s.cur, s.startErr }
func (s *svc) Stop() (portcheck.Snapshot, error)       { return s.cur, s.stopErr }
func (s *svc) Latest() (portcheck.Snapshot, bool)      { return s.cur, s.has }
func (s *svc) Get(id int64) (portcheck.Snapshot, bool) { return s.cur, s.has && id == s.cur.ID }

func setup(t *testing.T, s *svc) (*Area, map[string]server.Route) {
	t.Helper()
	if _, err := New(nil); err == nil {
		t.Fatal("an area without a service")
	}
	a, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	r := rec{got: map[string]server.Route{}}
	if err := a.Register(&r); err != nil || len(r.got) != 3 {
		t.Fatalf("%v %v", r.got, err)
	}
	for id, rt := range r.got {
		if rt.Role != server.RoleOwner || len(rt.Body) != 0 {
			t.Errorf("%s: not owner only, or takes fields (the table is fixed)", id)
		}
	}
	return a, r.got
}

func call(rt server.Route) server.Answer {
	return rt.Handler(&server.Request{Ctx: context.Background()})
}

// TestRunStopStatusAndJob: a start is a job of kind portcheck; busy and idle stop are refused;
// the status names the fixed table; the job store finds the newest run only.
// noOtherJobs: ids of another run, kind or form are not found.
func noOtherJobs(t *testing.T, a *Area) {
	t.Helper()
	for _, id := range []string{"portcheck-2", "trace-3", "portcheck-x"} {
		if _, ok := a.Job(id); ok {
			t.Errorf("%s found", id)
		}
	}
}

func TestRunStopStatusAndJob(t *testing.T) {
	s := &svc{cur: portcheck.Snapshot{ID: 3, State: portcheck.StateRunning, StartedTS: 1}}
	a, routes := setup(t, s)
	if ans := call(routes[RouteStatus]); ans.Body.(statusBody).Latest != nil || len(ans.Body.(statusBody).Table) != 8 {
		t.Fatalf("status before a run: %+v", ans)
	}
	if ans := call(routes[RouteRun]); ans.Status != http.StatusAccepted || ans.Err != nil {
		t.Fatalf("start: %+v", ans)
	}
	s.startErr = portcheck.ErrBusy
	if ans := call(routes[RouteRun]); ans.Err == nil || ans.Err.Code != "busy" {
		t.Fatalf("busy: %+v", ans)
	}
	s.has = true
	if b := call(routes[RouteStatus]).Body.(statusBody); !b.Running || b.Job != "portcheck-3" {
		t.Fatalf("status: %+v", b)
	}
	if j, ok := a.Job("portcheck-3"); !ok || j.Kind != "portcheck" || j.FinishedTS != nil {
		t.Fatalf("job: %+v %v", j, ok)
	}
	noOtherJobs(t, a)
	s.stopErr = portcheck.ErrNotRunning
	if ans := call(routes[RouteStop]); ans.Err == nil || ans.Err.Code != "not_running" {
		t.Fatalf("idle stop: %+v", ans)
	}
}
