//go:build !router

package speed_test

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	spd "nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/api/speed"
	"nmb/internal/web/server"
)

// Fix B2 against M-04's real runner: runner.Stop(0) cancels every job, scheduled ones too, so
// a page stop must cancel only the page's own job ids. A scheduled job that runs while the
// page's job waits behind it survives the page's stop.

// blockEngine waits until its context ends; it hands over each run's context.
type blockEngine struct{ started chan context.Context }

func (blockEngine) Code() string { return "iperf3" }
func (e blockEngine) Run(ctx context.Context, _ spd.Request) (spd.Result, error) {
	e.started <- ctx
	<-ctx.Done()
	return spd.Result{}, nil
}

type wiredLinks struct{}

func (wiredLinks) Route(int) (string, error) { return "wan0", nil }
func (wiredLinks) Facts(string) (budget.Facts, error) {
	return budget.Facts{Class: budget.ClassWired}, nil
}
func (wiredLinks) Bytes(string) (uint64, error) { return 0, nil }

// trustedStore: the usage windows are whole (as with counters on a stick).
type trustedStore struct{ *speedstore.Store }

func (s trustedStore) UsageView() (speedstore.Usage, speedstore.UsageTrust) {
	u, _ := s.Store.UsageView()
	return u, speedstore.UsageTrust{PeriodKnown: true, DayKnown: true}
}

func TestS02b_RealRunnerStopLeavesScheduledJob(t *testing.T) {
	clk := fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), time.UTC)
	st, err := speedstore.Open(speedstore.Options{Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	eng := blockEngine{started: make(chan context.Context, 8)}
	r := realRunner(t, clk, st, eng)
	t.Cleanup(r.Close)
	schedCtx, sched := startScheduled(t, clk, r, eng)
	area, err := speed.New(speed.Deps{Clock: clk, Runner: r, Rows: st, Engine: func() string { return "all" }})
	if err != nil {
		t.Fatal(err)
	}
	run, stop := routeOfArea(t, area, speed.RouteRun), routeOfArea(t, area, speed.RouteStop)
	a := run(&server.Request{Ctx: context.Background()})
	if a.Err != nil || a.Status != 202 {
		t.Fatalf("start: %+v", a.Err)
	}
	if a := stop(&server.Request{Ctx: context.Background()}); a.Err != nil || a.Status != 202 {
		t.Fatalf("stop: %d %+v", a.Status, a.Err)
	}
	// Close cancels what is left with the cause shutdown and waits for the jobs; a job keeps the
	// first cause it got, so the scheduled run's row reason says who stopped it.
	r.Close()
	v, ok := r.Job(sched)
	switch {
	case !ok:
		t.Fatalf("the runner no longer has the scheduled job %d", sched)
	case v.Class != "schedule" || len(v.Rows) != 1:
		t.Fatalf("the scheduled job is not the one run: %+v", v)
	case v.Rows[0].ReasonCode == "cancelled":
		t.Fatalf("the page's stop cancelled the scheduled job: %+v", v)
	case v.Rows[0].ReasonCode != "shutdown":
		t.Fatalf("the scheduled run ended for another reason (%s/%s), not the test's question: %+v",
			v.Rows[0].Status, v.Rows[0].ReasonCode, v)
	}
	if err := schedCtx.Err(); err == nil {
		t.Fatal("the scheduled run never ended")
	}
}

// realRunner is M-04's runner with one iPerf3 server, its schedule due after a minute.
func realRunner(t *testing.T, clk *fake.FakeClock, st *speedstore.Store, eng blockEngine) *runner.Runner {
	t.Helper()
	conf := speedconf.Read(speedconf.Source{Folder: filepath.Join(t.TempDir(), "none")})
	conf.Iperf.TargetHost, conf.Iperf.Duration = "192.0.2.10", 3
	conf.Iperf.AutoDirection, conf.Iperf.AutomatedEnabled = schema.IperfAutoDirectionBoth, true
	conf.Speedtest.ScheduleJitterPct = 0
	r, err := runner.New(runner.Options{Clock: clk, Engine: eng, EngineVersion: "t", Store: trustedStore{st},
		Settings: func() speedconf.Settings { return conf }, Links: wiredLinks{},
		Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no dial") },
		Line: func() string { return "up" }, Synced: func() (bool, bool) { return true, true }, FirstDelay: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// startScheduled starts the schedule, moves the fake clock once to exactly the first due time
// (FirstDelay) and waits, under the real hang guard only, for the scheduled run to reach the
// engine. The clock is not moved again, so no cycle deadline can pass while the test waits.
func startScheduled(t *testing.T, clk *fake.FakeClock, r *runner.Runner, eng blockEngine) (context.Context, int64) {
	t.Helper()
	r.Start()
	clk.Advance(time.Minute)
	ctx := tier.RealDeadline(t, 20*time.Second)
	var schedCtx context.Context
	select {
	case schedCtx = <-eng.started:
	case <-ctx.Done():
		t.Fatalf("the scheduled job did not reach the engine; runner %+v", r.Status())
	}
	st := r.Status()
	if v, ok := r.Job(st.JobID); !st.Running || !ok || v.Class != "schedule" {
		t.Fatalf("no running scheduled job after its start: status %+v, job %+v (found %v)", st, v, ok)
	}
	return schedCtx, st.JobID
}
