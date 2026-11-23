package iperf3

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/fakeserver"
)

// T-19, brief M-09 3.2 "Cancel": a cancelled run sends CLIENT_TERMINATE, closes everything and
// keeps no value, also when the download of "both" was already measured.
func TestCancelKeepsNoValue(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 64 << 10})
	srv.Push(fakeserver.Script{})
	clk := newClock()
	e := newEngine(t, DefaultLimits(), nil)
	ctx, cancel := context.WithCancelCause(context.Background())
	req := request(clk, srv, speed.DirectionBoth, 2)
	d := newDriver(clk, &req, defaultNeed, srv)
	done := make(chan speed.Result, 1)
	go func() {
		res, _ := e.Run(ctx, req)
		done <- res
	}()
	// download: its running sleep; then the 3-s pause; then the upload's running sleep, cancelled.
	for range 1 + 3 {
		if err := clk.BlockUntilWaiters(1, 5*time.Second); err != nil {
			t.Fatal(err)
		}
		d.waitWindow()
		clk.Advance(time.Second)
		settle(clk)
	}
	if err := clk.BlockUntilWaiters(1, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	cancel(errors.New("person pressed stop"))
	res := <-done
	if res.Reason != speed.ReasonCancelled {
		t.Fatalf("reason %q, want cancelled; %s", res.Reason, res.RawJSON)
	}
	noValues(t, res)
	srv.Seen(2)
	var terminated bool
	for _, err := range srv.Errors() {
		terminated = terminated || strings.Contains(err.Error(), "CLIENT_TERMINATE")
	}
	if !terminated {
		t.Errorf("the server never got CLIENT_TERMINATE: %v", srv.Errors())
	}
}

// T-28, KF-0230: a scheduled run whose budget is reached during the download stops with no
// values; its bytes are still counted.
func TestBudgetStopsTheRun(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 512 << 10})
	clk := newClock()
	req := request(clk, srv, speed.DirectionDown, 2)
	req.Budget = speed.Budget{Decided: true, MaxBytes: 256 << 10}
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req, srv)
	if res.Reason != speed.ReasonDataBudget {
		t.Fatalf("reason %q; %s", res.Reason, res.RawJSON)
	}
	noValues(t, res)
	if res.Usage.BytesDown < 256<<10 {
		t.Errorf("bytes down %d below the budget that stopped it", res.Usage.BytesDown)
	}
}

// T-28: an unlimited budget (a person-started run on a decided link, M-05) has no byte stop.
func TestUnlimitedBudgetRunsToTheEnd(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 512 << 10})
	clk := newClock()
	req := request(clk, srv, speed.DirectionDown, 2)
	req.Trigger = speed.TriggerPerson
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req, srv)
	if res.Reason != "" || res.Usage.BytesDown <= 256<<10 { // past the budget that stops TestBudgetStopsTheRun
		t.Errorf("reason %q bytes %d", res.Reason, res.Usage.BytesDown)
	}
}

// T-29, KF-0294: without a cap decision nothing starts, and nothing connects.
func TestUndecidedBudgetConnectsNothing(t *testing.T) {
	srv := startServer(t)
	clk := newClock()
	req := request(clk, srv, speed.DirectionBoth, 1)
	req.Budget = speed.Budget{}
	res, err := newEngine(t, DefaultLimits(), nil).Run(context.Background(), req)
	if err != nil || res.Reason != speed.ReasonBudgetUndecided || srv.Accepted() != 0 {
		t.Errorf("err %v reason %q accepted %d", err, res.Reason, srv.Accepted())
	}
}

// T-07, T-44, N14, T-35: a plan outside the limits is refused before any connection, never
// clamped; no server is not configured.
func TestPlanRefusedBeforeConnecting(t *testing.T) {
	cases := map[string]func(*speed.Request){
		"no server":    func(r *speed.Request) { r.Target.Host = "" },
		"option host":  func(r *speed.Request) { r.Target.Host = "-p" },
		"shell host":   func(r *speed.Request) { r.Target.Host = "a;b" },
		"port 0":       func(r *speed.Request) { r.Target.Port = 0 },
		"bad range":    func(r *speed.Request) { r.Target.RangeLast = r.Target.Port - 1 },
		"duration 0":   func(r *speed.Request) { r.Plan.Duration = 0 },
		"duration 16":  func(r *speed.Request) { r.Plan.Duration = 16 * time.Second },
		"half second":  func(r *speed.Request) { r.Plan.Duration = 1500 * time.Millisecond },
		"streams 0":    func(r *speed.Request) { r.Plan.Streams = 0 },
		"streams 5":    func(r *speed.Request) { r.Plan.Streams = 5 },
		"udp":          func(r *speed.Request) { r.Plan.Protocol = speed.ProtocolUDP },
		"bidir":        func(r *speed.Request) { r.Plan.Direction = speed.DirectionBidir },
		"omit":         func(r *speed.Request) { r.Plan.Omit = time.Second },
		"no direction": func(r *speed.Request) { r.Plan.Direction = "" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			srv := startServer(t)
			clk := newClock()
			req := request(clk, srv, speed.DirectionDown, 1)
			change(&req)
			res, err := newEngine(t, RouterLimits(), nil).Run(context.Background(), req)
			want := speed.ReasonPlanRefused
			if name == "no server" {
				want = speed.ReasonNotConfigured
			}
			if err != nil || res.Reason != want || srv.Accepted() != 0 {
				t.Errorf("err %v reason %q accepted %d", err, res.Reason, srv.Accepted())
			}
			noValues(t, res)
		})
	}
}

// Impossible result (brief M-09 3.6, REQ-CT-0004): a rate above the link's speed by more than
// 5 % is refused, with no value.
func TestImpossibleResult(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{})
	clk := newClock()
	req := request(clk, srv, speed.DirectionUp, 1)
	req.Link.SpeedBps = 1000 // the window moves at least 64 KiB in 1 s: over 0.5 Mbit/s on a 1 kbit/s link
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req, srv)
	if res.Reason != speed.ReasonImpossibleResult {
		t.Errorf("reason %q", res.Reason)
	}
	noValues(t, res)
}

// Router addendum, REQ-RM-0025: the process CPU time of the run is recorded, and a run that
// used nearly all of the usable CPUs is cpu_limited.
func TestCPURecordAndLimit(t *testing.T) {
	for _, tc := range []struct {
		step    time.Duration
		limited bool
	}{{100 * time.Millisecond, false}, {2 * time.Second, true}} {
		srv := startServer(t)
		srv.Push(fakeserver.Script{})
		clk := newClock()
		res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), &cpuStub{step: tc.step}), clk, request(clk, srv, speed.DirectionUp, 1), srv)
		if !res.CPU.Known || res.CPU.Time != tc.step || res.CPU.Limited != tc.limited || res.CPU.CPUs != 1 {
			t.Errorf("step %v: cpu %+v", tc.step, res.CPU)
		}
		if rec := decodeRecord(t, res); rec.CPU == nil || rec.CPU.Limited != tc.limited {
			t.Errorf("step %v: record cpu %+v", tc.step, rec.CPU)
		}
	}
}

// The CPU reading of the real process works where the engine runs (getrusage).
func TestProcessCPUTime(t *testing.T) {
	if d, ok := processCPUTime(); !ok || d <= 0 {
		t.Errorf("processCPUTime = %v, %v", d, ok)
	}
}
