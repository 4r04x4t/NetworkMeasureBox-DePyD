//go:build !router

package speed_test

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"runtime"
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
	r.Start()
	ctx := tier.RealDeadline(t, 20*time.Second)
	var schedCtx context.Context
	for schedCtx == nil {
		if ctx.Err() != nil {
			t.Fatal("the scheduled job did not start")
		}
		clk.Advance(time.Second)
		select {
		case schedCtx = <-eng.started:
		default:
			runtime.Gosched()
		}
	}
	sched := r.Status().JobID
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
	if v, _ := r.Job(sched); v.Class != "schedule" || len(v.Rows) != 1 || v.Rows[0].ReasonCode != "shutdown" {
		t.Fatalf("the scheduled job was stopped by the page's stop: %+v", v)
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
