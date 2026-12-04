package iperf3

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/fakeserver"
	"nmb/internal/testbed/tier"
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
	// Drive the download's window and the 3-s pause; stop at the first sleep after the upload's
	// three connections (control and two streams): its window, which the cancel ends.
	hung := tier.RealDeadline(t, 30*time.Second)
	for hung.Err() == nil {
		if clk.BlockUntilWaiters(1, 20*time.Millisecond) != nil {
			continue
		}
		if srv.Accepted() >= 6 {
			break
		}
		d.waitWindow()
		clk.Advance(time.Second)
		settle(clk)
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

// T-28, KF-0230, N-2 (inside the window): a scheduled run whose budget is reached during the
// download's window stops with no values; its bytes are still counted.
func TestBudgetStopsTheRun(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 512 << 10})
	clk := newClock()
	req := request(clk, srv, speed.DirectionDown, 2)
	req.Budget = speed.Budget{Decided: true, MaxBytes: 256 << 10}
	res := runDrivenNeed(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req, 1<<20, srv)
	if res.Reason != speed.ReasonDataBudget {
		t.Fatalf("reason %q; %s", res.Reason, res.RawJSON)
	}
	noValues(t, res)
	if res.Usage.BytesDown < 256<<10 {
		t.Errorf("bytes down %d below the budget that stopped it", res.Usage.BytesDown)
	}
	if decodeRecord(t, res).BudgetAfter {
		t.Errorf("a stop inside the window flagged as after it")
	}
}

// N-2 (before the window): a spent budget starts nothing and connects nothing.
func TestSpentBudgetConnectsNothing(t *testing.T) {
	srv := startServer(t)
	clk := newClock()
	req := request(clk, srv, speed.DirectionDown, 1)
	req.Budget = speed.Budget{Decided: true, MaxBytes: 0}
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req, srv)
	if res.Reason != speed.ReasonDataBudget || srv.Accepted() != 0 {
		t.Errorf("reason %q accepted %d", res.Reason, srv.Accepted())
	}
	noValues(t, res)
}

// N-2 (after the window, decision of round 3): bytes in flight at TEST_END that cross the budget
// leave the measurement as it is (value kept, reason ok), are all counted, and are flagged in
// raw_json for M-05.
func TestBudgetCrossedAfterTheWindowKeepsTheValue(t *testing.T) {
	const pre, tail = 128 << 10, 128 << 10
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: pre, TailBytes: tail})
	clk := newClock()
	req := request(clk, srv, speed.DirectionDown, 2)
	req.Budget = speed.Budget{Decided: true, MaxBytes: 2*pre + tail} // crossed only by the tail
	res := runDrivenNeed(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req, 2*pre, srv)
	if res.Reason != "" || res.DownBps == nil {
		t.Fatalf("reason %q; %s", res.Reason, res.RawJSON)
	}
	if res.Usage.BytesDown != 2*(pre+tail) {
		t.Errorf("bytes down %d, want every byte %d (the tail after TEST_END included)", res.Usage.BytesDown, 2*(pre+tail))
	}
	if rec := decodeRecord(t, res); !rec.BudgetAfter || !rec.Tries[0].BudgetAfter {
		t.Errorf("budget_exceeded_after_window not set: %s", res.RawJSON)
	}
}

// Orchestrator, round 3: in "both", a download that crossed the budget after its window leaves
// none for the upload, which does not start: the row is partial, the download value and its
// flag kept, the upload data_budget_reached with no value and no connection.
func TestBothKeepsDownloadWhenBudgetSpentAfterItsWindow(t *testing.T) {
	const pre, tail = 128 << 10, 128 << 10
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: pre, TailBytes: tail})
	clk := newClock()
	req := request(clk, srv, speed.DirectionBoth, 2)
	req.Budget = speed.Budget{Decided: true, MaxBytes: 2*pre + tail}
	res := runDrivenNeed(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req, 2*pre, srv)
	if res.Reason != speed.ReasonPartial || res.DownBps == nil || res.UpBps != nil {
		t.Fatalf("reason %q down %v up %v; %s", res.Reason, res.DownBps, res.UpBps, res.RawJSON)
	}
	if res.Up == nil || res.Up.Reason != speed.ReasonDataBudget || res.Up.Measured {
		t.Errorf("upload outcome %+v", res.Up)
	}
	if rec := decodeRecord(t, res); !rec.BudgetAfter || !rec.Tries[0].BudgetAfter {
		t.Errorf("budget_exceeded_after_window not kept: %s", res.RawJSON)
	}
	if got := srv.Accepted(); got != 3 {
		t.Errorf("%d connections, want the download's 3 (control and 2 streams) only", got)
	}
}

// R3-1 of round 4: the drain after IPERF_DONE counts what the server still sends before it closes
// the streams (fails with a drain that returns at once).
func TestDrainCountsBytesAfterTheEnd(t *testing.T) {
	const pre, after = 64 << 10, 96 << 10
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: pre, AfterDone: after})
	clk := newClock()
	req := request(clk, srv, speed.DirectionDown, 2)
	res := runDrivenNeed(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req, 2*pre, srv)
	if res.Reason != "" || res.Usage.BytesDown != 2*(pre+after) {
		t.Errorf("reason %q bytes down %d, want %d (the bytes after IPERF_DONE included); %s", res.Reason, res.Usage.BytesDown, 2*(pre+after), res.RawJSON)
	}
}

// Orchestrator, round 4: a cancel during the drain (after IPERF_DONE) keeps the measured value,
// because the test was complete; the bytes read until then are counted.
func TestCancelDuringDrainKeepsTheValue(t *testing.T) {
	const pre, after = 64 << 10, 32 << 10
	srv := startServer(t)
	sent, open := make(chan struct{}), make(chan struct{})
	defer close(open)
	srv.Push(fakeserver.Script{DownBytes: pre, AfterDone: after, DoneSent: sent, KeepOpen: open})
	clk := newClock()
	req := request(clk, srv, speed.DirectionDown, 2)
	d := newDriver(clk, &req, 2*pre, srv)
	ctx, cancel := context.WithCancelCause(context.Background())
	done := make(chan speed.Result, 1)
	go func() {
		res, _ := newEngine(t, DefaultLimits(), nil).Run(ctx, req)
		done <- res
	}()
	if err := clk.BlockUntilWaiters(1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	d.waitWindow()
	clk.Advance(time.Second)
	<-sent // the client has sent IPERF_DONE and drains: the fake holds the streams open
	hung := tier.RealDeadline(t, 30*time.Second)
	for d.meter.Load().BytesDown < 2*(pre+after) && hung.Err() == nil {
		_ = clk.BlockUntilWaiters(1<<20, pollEvery)
	}
	cancel(errors.New("person pressed stop"))
	res := <-done
	if res.Reason != "" || res.DownBps == nil {
		t.Fatalf("reason %q down %v: a cancel after the complete test dropped its value", res.Reason, res.DownBps)
	}
	if res.Usage.BytesDown != 2*(pre+after) {
		t.Errorf("bytes down %d, want %d", res.Usage.BytesDown, 2*(pre+after))
	}
}

// T-28: an unlimited budget (a person-started run on a decided link, M-05) has no byte stop,
// and every byte is counted.
func TestUnlimitedBudgetRunsToTheEnd(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 512 << 10})
	clk := newClock()
	req := request(clk, srv, speed.DirectionDown, 2)
	req.Trigger = speed.TriggerPerson
	res := runDrivenNeed(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req, 2*512<<10, srv)
	if res.Reason != "" || res.Usage.BytesDown != 2*512<<10 {
		t.Errorf("reason %q bytes %d, want %d", res.Reason, res.Usage.BytesDown, 2*512<<10)
	}
}

// N-1 of round 3: the live figure is a Meter the runner polls; a poller that never stops, and
// one that is stuck, cannot hold the run: it returns within 1 s of a cancel.
func TestStuckMeterReaderDoesNotHoldRun(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 64 << 10})
	clk := newClock()
	req := request(clk, srv, speed.DirectionDown, 2)
	d := newDriver(clk, &req, defaultNeed, srv)
	stuck := make(chan struct{})
	defer close(stuck)
	go func() {
		_ = req.Meter.Load()
		<-stuck // a reader that hangs while holding nothing the engine needs
	}()
	go func() {
		for {
			select {
			case <-stuck:
				return
			default:
				_ = req.Meter.Load()
			}
		}
	}()
	ctx, cancel := context.WithCancelCause(context.Background())
	done := make(chan speed.Result, 1)
	go func() {
		res, _ := newEngine(t, DefaultLimits(), nil).Run(ctx, req)
		done <- res
	}()
	if err := clk.BlockUntilWaiters(1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	d.waitWindow()
	limit := tier.RealDeadline(t, time.Second)
	cancel(errors.New("person pressed stop"))
	select {
	case res := <-done:
		if res.Reason != speed.ReasonCancelled {
			t.Errorf("reason %q", res.Reason)
		}
	case <-limit.Done():
		t.Fatalf("Run still running 1 s after the cancel")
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
	}{{100 * time.Millisecond, false}, {time.Hour, true}} {
		// the run's elapsed fake time is whole driver steps and differs with the machine's speed
		// (4 s on the Pi): the CPU figures are far on either side of 85 % of any such time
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
