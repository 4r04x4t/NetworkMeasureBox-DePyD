//go:build !router

package traceroute

import (
	"context"
	"net/http"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/trace"
	"nmb/internal/web/server"
)

func TestMain(m *testing.M) { host.Main(m) }

type rec struct{ got map[string]server.Route }

func (r *rec) Register(rt server.Route) error { r.got[rt.ID] = rt; return nil }

type svc struct {
	startErr error
	stopErr  error
	cur      trace.Snapshot
	has      bool
	asked    trace.Request
}

func (s *svc) Start(r trace.Request) (trace.Snapshot, error) {
	s.asked = r
	return s.cur, s.startErr
}
func (s *svc) Stop() (trace.Snapshot, error)  { return s.cur, s.stopErr }
func (s *svc) Latest() (trace.Snapshot, bool) { return s.cur, s.has }
func (s *svc) Get(id int64) (trace.Snapshot, bool) {
	return s.cur, s.has && id == s.cur.ID
}

func setup(t *testing.T, s *svc) map[string]server.Route {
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
		if rt.Role != server.RoleOwner {
			t.Errorf("%s is not owner only", id)
		}
	}
	return r.got
}

func call(rt server.Route) server.Answer {
	return rt.Handler(&server.Request{Ctx: context.Background()})
}

// A start is a job of kind trace with Python's defaults (ICMP, 30 hops, auto); a second start
// while one runs is busy (409).
func TestRunStartsAJob(t *testing.T) {
	s := &svc{cur: trace.Snapshot{ID: 4, State: trace.StateRunning, StartedTS: 1}}
	routes := setup(t, s)
	ans := call(routes[RouteRun])
	if ans.Status != http.StatusAccepted || ans.Err != nil {
		t.Fatalf("start: %+v", ans)
	}
	if s.asked.Method != trace.MethodICMP || s.asked.MaxHops != trace.DefaultHops || s.asked.Family != trace.FamilyAuto {
		t.Fatalf("defaults: %+v", s.asked)
	}
	s.startErr = trace.ErrBusy
	if ans := call(routes[RouteRun]); ans.Err == nil || ans.Err.Code != "busy" {
		t.Fatalf("busy: %+v", ans)
	}
	s.startErr = trace.ErrTarget
	if ans := call(routes[RouteRun]); ans.Err == nil || ans.Err.Issues[0].Field != "target" {
		t.Fatalf("bad target: %+v", ans)
	}
}

func TestStopAndStatus(t *testing.T) {
	s := &svc{stopErr: trace.ErrNotRunning}
	routes := setup(t, s)
	if ans := call(routes[RouteStop]); ans.Err == nil || ans.Err.Code != "not_running" {
		t.Fatalf("stop when idle: %+v", ans)
	}
	if b := call(routes[RouteStatus]).Body.(statusBody); b.Latest != nil || b.Running {
		t.Fatalf("status before the first run: %+v", b)
	}
	s.cur, s.has = trace.Snapshot{ID: 2, State: trace.StateFailed, End: "resolve", StartedTS: 1, FinishedTS: 2}, true
	if b := call(routes[RouteStatus]).Body.(statusBody); b.Running || b.Job != "trace-2" {
		t.Fatalf("status: %+v", b)
	}
}

func TestJobs(t *testing.T) {
	s := &svc{cur: trace.Snapshot{ID: 2, State: trace.StateFailed, End: "resolve", StartedTS: 1, FinishedTS: 2}, has: true}
	a, _ := New(s)
	j, ok := a.Job("trace-2")
	if !ok || j.State != server.JobFailed || j.Error == nil || j.Error.Code != "resolve" || *j.FinishedTS != 2 {
		t.Fatalf("job: %+v %v", j, ok)
	}
	for _, id := range []string{"trace-1", "speed-2", "trace-02", "trace-x"} {
		if _, ok := a.Job(id); ok {
			t.Errorf("%s found", id)
		}
	}
}
