//go:build !router

package speed_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/speed/runner"
	"nmb/internal/web/api/speed"
	"nmb/internal/web/server"
)

// S02-R06, KF-0489, KF-0062: every member checked; a refusal submits nothing.
func TestS02b_RunInput(t *testing.T) {
	cases := []struct {
		name, body, engine string
		status             int
		code               string
	}{
		{"unknown engine", `{"engine":"speedtest"}`, "all", 400, "not_allowed"},
		{"ookla not on this build", `{"engine":"ookla"}`, "all", 501, "not_supported"},
		{"librespeed not on this build", `{"engine":"librespeed"}`, "all", 501, "not_supported"},
		{"setting names an engine this build lacks", `{}`, "ookla", 501, "not_supported"},
		{"server_id not an integer", `{"server_id":"12"}`, "all", 400, "type"},
		{"server_id with iperf3", `{"engine":"iperf3","server_id":12}`, "all", 400, "not_allowed"},
		{"server_id out of range", `{"server_id":0}`, "all", 400, "range"},
		{"named interface", `{"interface":"eth1"}`, "all", 501, "not_supported"},
		{"alias target_iface named", `{"target_iface":"wan"}`, "all", 501, "not_supported"},
		{"interface with slash", `{"interface":"a/b"}`, "all", 400, "pattern"},
		{"interface too long", `{"interface":"abcdefghijklmnop"}`, "all", 400, "length"},
		{"unknown member", `{"engines":"all"}`, "all", 400, "unknown_field"},
		{"not an object", `[]`, "all", 400, "not_object"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newBed(t)
			b.engine = c.engine
			a := b.do("POST", "/api/speedtest", c.body)
			if a.status != c.status || a.code(t) != c.code {
				t.Fatalf("%d %s, want %d %s", a.status, a.body, c.status, c.code)
			}
			if n := b.run.submits(); n != 0 {
				t.Fatalf("%d submits on a refusal", n)
			}
		})
	}
	for _, body := range []string{``, `{}`, `{"engine":"iperf3"}`, `{"engine":"all","interface":"auto"}`} {
		b := newBed(t)
		if a := b.do("POST", "/api/speedtest", body); a.status != 202 {
			t.Fatalf("%q: %d %s", body, a.status, a.body)
		}
	}
}

// S02-R07, KF-0387, KF-0229, T-JOB-1: of 50 starts at one instant one is taken, the others are
// 409 busy naming the job; the runner's lock was taken before the 202.
func TestS02b_TwoStartsOneJob(t *testing.T) {
	b := newBed(t)
	run := routeOf(t, b, speed.RouteRun)
	var wg sync.WaitGroup
	answers := make([]server.Answer, 50)
	for i := range answers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i] = run(&server.Request{Ctx: context.Background(), RouteID: speed.RouteRun, Session: true})
		}()
	}
	wg.Wait()
	ok := 0
	for _, a := range answers {
		switch {
		case a.Err == nil && a.Status == 202:
			ok++
		case a.Err != nil && a.Err.Code == "busy" && a.Err.Params["job"] == "speed-1":
		default:
			t.Fatalf("answer %+v %+v", a, a.Err)
		}
	}
	if ok != 1 || b.run.submits() != 1 {
		t.Fatalf("%d started, %d submits", ok, b.run.submits())
	}
	if c := b.run.calls; len(c) < 2 || c[0] != "submit" || c[1] != "locked" {
		t.Fatalf("runner calls %v", c)
	}
}

// T-JOB-1 over HTTP: start (202 with Location), a second start 409 busy, stop 202 stopping,
// then jobs.get shows the real final state (KF-0237).
func TestS02b_TJob1(t *testing.T) {
	b := newBed(t)
	a := b.do("POST", "/api/speedtest", `{}`)
	if a.status != 202 || a.header.Get("Location") != "/api/jobs/speed-1" {
		t.Fatalf("start: %d %v %s", a.status, a.header, a.body)
	}
	if a = b.do("POST", "/api/speedtest", `{}`); a.status != 409 || a.code(t) != "busy" {
		t.Fatalf("second: %d %s", a.status, a.body)
	}
	a = b.do("POST", "/api/speedtest/stop", `{}`)
	job, _ := a.json(t)["job"].(map[string]any)
	if a.status != 202 || job["id"] != "speed-1" {
		t.Fatalf("stop: %d %s", a.status, a.body)
	}
	if a = b.do("GET", "/api/jobs/speed-1", ""); !strings.Contains(string(a.body), `"state":"cancelled"`) {
		t.Fatalf("jobs.get: %d %s", a.status, a.body)
	}
}

// S02-R08, KF-0237: nothing running is 200 running:false; running is 202 stopping (the
// runner's cancel takes time: the job shows stopping until it is done), then cancelled.
func TestS02b_StopTellsTruth(t *testing.T) {
	b := newBed(t)
	if a := b.do("POST", "/api/speedtest/stop", `{}`); a.status != 200 || string(a.body) != `{"running":false}` {
		t.Fatalf("idle stop: %d %s", a.status, a.body)
	}
	b.do("POST", "/api/speedtest", `{}`)
	b.clk.Advance(5 * time.Second)
	slow := &slowStop{fakeRunner: b.run}
	area, _ := speed.New(speed.Deps{Clock: b.clk, Runner: slow, Rows: b.rows, Engine: func() string { return "all" }})
	runFn := routeOfArea(t, area, speed.RouteRun)
	stopFn := routeOfArea(t, area, speed.RouteStop)
	b.run.finish(1, "ok", "")
	if a := runFn(&server.Request{Ctx: context.Background()}); a.Status != 202 {
		t.Fatalf("start: %+v", a.Err)
	}
	a := stopFn(&server.Request{Ctx: context.Background()})
	body, _ := json.Marshal(a.Body)
	if a.Status != 202 || !strings.Contains(string(body), `"state":"stopping"`) {
		t.Fatalf("stop: %d %s", a.Status, body)
	}
	b.run.Stop(2) // the runner's cancel lands
	if j, _ := area.Job("speed-2"); j.State != server.JobCancelled {
		t.Fatalf("final state %q", j.State)
	}
	// via the server too: the stop on the alias address
	b.do("POST", "/api/speedtest", `{}`) // limited: 60 s
	b.clk.Advance(time.Minute)
	b.do("POST", "/api/speedtest", `{}`)
	if a := b.do("POST", "/api/speedtest/cancel", `{}`); a.status != 202 {
		t.Fatalf("cancel alias: %d %s", a.status, a.body)
	}
}

// slowStop is a runner whose cancel is asked but lands later.
type slowStop struct{ *fakeRunner }

func (s *slowStop) Stop(id int64) []int64 {
	if v, ok := s.Job(id); ok && v.State != "done" {
		return []int64{id}
	}
	return nil
}

// S02-R09: the stop cancels only the page's jobs, never a scheduled one.
func TestS02b_StopLeavesScheduledJob(t *testing.T) {
	b := newBed(t)
	sched := b.run.schedule()
	b.do("POST", "/api/speedtest", `{}`) // queued behind it
	a := b.do("POST", "/api/speedtest/stop", `{}`)
	if a.status != 202 {
		t.Fatalf("stop: %d %s", a.status, a.body)
	}
	if v, _ := b.run.Job(sched); v.State != "running" {
		t.Fatalf("scheduled job %+v", v)
	}
	if v, _ := b.run.Job(sched + 1); v.State != "done" || v.Reason != "cancelled" {
		t.Fatalf("page job %+v", v)
	}
}

// S02-R08 (minor 4): only a scheduled job runs: 200 running true, stoppable false, nothing cancelled.
func TestS02b_StopOnlyScheduled(t *testing.T) {
	b := newBed(t)
	sched := b.run.schedule()
	a := b.do("POST", "/api/speedtest/stop", `{}`)
	if a.status != 200 || string(a.body) != `{"running":true,"stoppable":false}` {
		t.Fatalf("%d %s", a.status, a.body)
	}
	if v, _ := b.run.Job(sched); v.State != "running" {
		t.Fatalf("scheduled job %+v", v)
	}
}

// RT-WEB-2 limits, global for the box (orchestrator 2026-12-03): 60 s between starts, 6 an
// hour, one stop in 5 s; 429 with retry_after_s; a refused start counts.
func TestS02b_AreaLimitsGlobal(t *testing.T) {
	b := newBed(t)
	b.do("POST", "/api/speedtest", `{}`)
	b.run.finish(1, "ok", "")
	a := b.do("POST", "/api/speedtest", `{}`)
	if a.status != 429 || a.code(t) != "rate_limited" || a.header.Get("Retry-After") == "" {
		t.Fatalf("gap: %d %s", a.status, a.body)
	}
	for i := 0; i < 5; i++ {
		b.clk.Advance(time.Minute)
		b.run.submitErr = runner.ErrNotConfigured
		if a = b.do("POST", "/api/speedtest", `{}`); a.status != 409 || a.code(t) != "not_configured" {
			t.Fatalf("start %d: %d %s", i, a.status, a.body)
		}
	}
	b.clk.Advance(time.Minute)
	if a = b.do("POST", "/api/speedtest", `{}`); a.status != 429 {
		t.Fatalf("seventh in the hour: %d %s", a.status, a.body)
	}
	b.do("POST", "/api/speedtest/stop", `{}`)
	if a = b.do("POST", "/api/speedtest/stop", `{}`); a.status != 429 {
		t.Fatalf("second stop: %d %s", a.status, a.body)
	}
}

// The runner's refusals map to their codes (brief 4.2).
func TestS02b_RunnerRefusals(t *testing.T) {
	for err, code := range map[error]string{runner.ErrQueueFull: "busy", runner.ErrClosed: "unavailable"} {
		b := newBed(t)
		b.run.submitErr = err
		if a := b.do("POST", "/api/speedtest", `{}`); a.code(t) != code {
			t.Fatalf("%v: %d %s", err, a.status, a.body)
		}
	}
}

// S02-R10: each runner state and outcome is a 4.13 state; error only on failed.
func TestS02b_JobsGetMapsStates(t *testing.T) {
	b := newBed(t)
	cases := []struct {
		state, outcome, reason, want, code string
	}{
		{"queued", "", "", "queued", ""},
		{"running", "", "", "running", ""},
		{"done", "ok", "", "done", ""},
		{"done", "skipped", "cancelled", "cancelled", ""},
		{"done", "error", "", "failed", "engine_error"},
		{"done", "skipped", "busy", "failed", "busy"},
		{"done", "skipped", "shutdown", "failed", "shutdown"},
	}
	for i, c := range cases {
		id := int64(100 + i)
		b.run.jobs[id] = &runner.JobView{ID: id, Class: "person", State: c.state, Outcome: c.outcome, Reason: c.reason,
			Rows: []runner.RowSummary{{ID: 7, Status: "error", ReasonCode: "engine_error", Stored: true}}}
		a := b.do("GET", "/api/jobs/speed-"+itoa(id), "")
		job, _ := a.json(t)["job"].(map[string]any)
		e, hasErr := job["error"].(map[string]any)
		if a.status != 200 || job["state"] != c.want || hasErr != (c.code != "") || (hasErr && e["code"] != c.code) {
			t.Fatalf("%+v: %d %s", c, a.status, a.body)
		}
		if hasErr && e["key"] != "api.error.speed."+c.code {
			t.Fatalf("key %v", e["key"])
		}
	}
	if a := b.do("GET", "/api/jobs/speed-999", ""); a.status != 404 {
		t.Fatalf("unknown job: %d", a.status)
	}
	if j, ok := b.area.Job("iperf-1"); ok {
		t.Fatalf("other kind answered %+v", j)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// captured registers the area's routes into a map.
type captured struct {
	routes map[string]server.Route
	topics map[string]server.Topic
}

func (c *captured) Register(r server.Route) error      { c.routes[r.ID] = r; return nil }
func (c *captured) RegisterTopic(t server.Topic) error { c.topics[t.Name] = t; return nil }

func capture(t *testing.T, a *speed.Area) *captured {
	t.Helper()
	c := &captured{routes: map[string]server.Route{}, topics: map[string]server.Topic{}}
	if err := a.Register(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func routeOf(t *testing.T, b *bed, id string) server.Handler { return routeOfArea(t, b.area, id) }

func routeOfArea(t *testing.T, a *speed.Area, id string) server.Handler {
	t.Helper()
	r, ok := capture(t, a).routes[id]
	if !ok {
		t.Fatalf("no route %s", id)
	}
	return r.Handler
}
