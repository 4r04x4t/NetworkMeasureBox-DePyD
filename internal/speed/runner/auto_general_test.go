//go:build !router

package runner

import (
	"context"
	"errors"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/sched"
	"nmb/internal/speedstore"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/tier"
)

// The measurement automation's tests (package AUTO): the cron schedule, the traffic gate, the
// iPerf3 fleet and Ookla's safe interval.

// autoBox is the Auto the runner reads, changed by the test.
type autoBox struct {
	mu sync.Mutex
	a  Auto
}

func (b *autoBox) get() Auto {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.a
}

func (b *autoBox) set(a Auto) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.a = a
}

// newAuto is newMulti with Options.Auto.
func newAuto(t *testing.T, a Auto) (*multi, *autoBox) {
	t.Helper()
	clk := tclock.New(testStart(), time.UTC)
	st, err := speedstore.Open(speedstore.Options{Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, clk: clk, eng: &fakeEngine{}, links: &fakeLinks{step: 100}, store: &testStore{Store: st},
		conf: defaults(t), line: "up", sync: true}
	multiDefaults(&f.conf)
	m := &multi{fixture: f, ls: &httpEngine{}}
	box := &autoBox{a: a}
	r, err := New(Options{Clock: clk, Engine: f.eng, GeneralOptions: GeneralOptions{Engines: []EngineMaker{m.maker()},
		Lookup: m.lookup, Auto: box.get}, EngineVersion: "m09a.1", Store: f.store, Settings: f.settings, Links: f.links,
		Dial: func(_ context.Context, network, addr string) (net.Conn, error) {
			return nil, errors.New("dial " + network + " " + addr)
		}, Line: f.lineState, Synced: f.synced, FirstDelay: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	t.Cleanup(r.Close)
	return m, box
}

// settleGate is idle() for a job that samples the gate: a running job with a pending timer is
// let through its sample window.
func (f *fixture) settleGate() {
	f.t.Helper()
	limit := tier.RealDeadline(f.t, 5*time.Minute).Done()
	for {
		before := f.clk.Pending()
		st := f.r.Status()
		if before == 1 && f.clk.Pending() == 1 && !st.Running && st.Sched.State != sched.StateRunning {
			return
		}
		if st.Running && before >= 1 {
			f.clk.Advance(gateWindow)
		}
		select {
		case <-limit:
			f.t.Fatalf("the schedule never slept: %+v", st)
		default:
			runtime.Gosched()
		}
	}
}

func (f *fixture) passGate(d, step time.Duration) {
	f.t.Helper()
	for d > 0 {
		f.settleGate()
		s := min(step, d)
		f.clk.Advance(s)
		d -= s
	}
	f.settleGate()
}

// rowMinutes are the minute of the hour of each row's time.
func rowMinutes(rows []speedstore.Row) []int {
	var out []int
	for _, r := range rows {
		out = append(out, time.UnixMilli(r.TS).UTC().Minute())
	}
	return out
}

func lsOnly(c *speedconf.Settings) {
	c.Speedtest.AutomatedEngine = schema.SpeedtestAutomatedEngineLibrespeed
}

// AUTO-1: on cron ticks, the engines' intervals not applied, the next tick shown.
func TestCronTicks(t *testing.T) {
	m, _ := newAuto(t, Auto{Cron: "*/15 * * * *"})
	m.edit(func(c *speedconf.Settings) {
		lsOnly(c)
		c.Speedtest.LibreSpeed.IntervalMin = 120
	})
	m.r.Start()
	m.pass(50*time.Minute, time.Minute) // 10:00 -> 10:50: ticks 10:15, 10:30, 10:45
	got := rowMinutes(m.rows())
	if len(got) != 3 || got[0] != 15 || got[1] != 30 || got[2] != 45 {
		t.Fatalf("rows at minutes %v", got)
	}
	st := m.r.Status()
	if st.Cron != "*/15 * * * *" || time.UnixMilli(st.NextRunTS).UTC().Minute() != 0 {
		t.Fatalf("status cron %q next %v", st.Cron, time.UnixMilli(st.NextRunTS).UTC())
	}
}

// AUTO-1: an empty cron is the intervals' schedule (the default).
func TestCronOffIsIntervals(t *testing.T) {
	m, box := newAuto(t, Auto{})
	m.edit(lsOnly)
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	if len(m.rows()) != 1 || m.r.Status().Cron != "" {
		t.Fatalf("rows %s", engines(m.rows()))
	}
	box.set(Auto{Cron: "0 * * * *"})
	m.pass(70*time.Minute, time.Minute)
	if got := rowMinutes(m.rows()); len(got) != 2 || got[1] != 0 {
		t.Fatalf("after cron on: minutes %v", got)
	}
}

// AUTO-1: ticks missed while the box slept: one run when the newest is within the grace, none
// when it is older; never one run per missed tick.
func TestCronMissedTicks(t *testing.T) {
	m, _ := newAuto(t, Auto{Cron: "*/15 * * * *"})
	m.edit(lsOnly)
	m.r.Start()
	m.idle()
	m.clk.Advance(2*time.Hour + 7*time.Minute) // 12:07: newest missed tick 12:00, 7 min late
	m.idle()
	if n := len(m.rows()); n != 1 {
		t.Fatalf("%d runs after a sleep within the grace, want 1", n)
	}
	m.clk.Advance(2*time.Hour + 37*time.Minute) // 14:44: newest missed 14:30, 14 min late
	m.idle()
	if n := len(m.rows()); n != 1 || m.r.Status().CronMissed != 1 {
		t.Fatalf("%d runs, missed %d after a long sleep", n, m.r.Status().CronMissed)
	}
	m.pass(2*time.Minute, time.Minute) // 14:45
	if n := len(m.rows()); n != 2 {
		t.Fatalf("%d runs at the next tick", n)
	}
}

// AUTO-1: a clock stepped back moves the next tick earlier, not an hour of waiting.
func TestCronClockStepBack(t *testing.T) {
	m, _ := newAuto(t, Auto{Cron: "0 * * * *"})
	m.edit(lsOnly)
	m.r.Start()
	m.pass(30*time.Minute, time.Minute) // 10:30, next 11:00
	m.clk.StepWall(-2 * time.Hour)      // 08:30
	m.pass(35*time.Minute, time.Minute) // 09:05: the 09:00 tick ran
	if n := len(m.rows()); n != 1 {
		t.Fatalf("%d runs after the step back", n)
	}
}

// AUTO-1: a cron that is not five fields refuses the schedule; nothing runs.
func TestCronRefused(t *testing.T) {
	m, _ := newAuto(t, Auto{Cron: "*/5 * * *"})
	m.edit(lsOnly)
	m.r.Start()
	m.pass(30*time.Minute, time.Minute)
	st := m.r.Status()
	if len(m.rows()) != 0 || st.Sched.State != sched.StateRefused || st.Sched.Key != "speedtest.schedule_cron" {
		t.Fatalf("rows %d, state %+v", len(m.rows()), st.Sched)
	}
}

// AUTO-1: cron keeps the quiet window and the line's holds.
func TestCronHeldByLine(t *testing.T) {
	m, _ := newAuto(t, Auto{Cron: "*/15 * * * *"})
	m.edit(lsOnly)
	m.setLine("down")
	m.r.Start()
	m.pass(20*time.Minute, time.Minute)
	if len(m.ls.calls()) != 0 {
		t.Fatal("ran with the line down")
	}
	m.setLine("up")
	m.pass(8*time.Minute, time.Minute) // 10:28: 10:15's retry within the grace
	if len(m.ls.calls()) != 1 {
		t.Fatalf("%d runs after the line came up", len(m.ls.calls()))
	}
}

// AUTO-2: Threshold's vectors (Python get_effective_threshold_kbps).
func TestGateThreshold(t *testing.T) {
	for _, v := range []struct {
		g     Gate
		kbps  int64
		basis string
		on    bool
	}{
		{Gate{}, 0, "", false},
		{Gate{Mode: GatePercent, Percent: 2, ContractDownMbps: 100}, 2000, GateBasisContract, true},
		{Gate{Mode: GatePercent, Percent: 0.1, ContractDownMbps: 10}, 200, GateBasisContract, true},
		{Gate{Mode: GatePercent, Percent: 2, Kbps: 500}, 500, GateBasisNoContract, true},
		{Gate{Mode: GateFixed, Kbps: 50}, 100, GateBasisFixed, true},
	} {
		k, b, on := v.g.Threshold()
		if k != v.kbps || b != v.basis || on != v.on {
			t.Errorf("%+v: %d %s %v", v.g, k, b, on)
		}
	}
}

// AUTO-2: a busy line skips the scheduled run (row skipped, traffic_gated); a quiet one runs;
// a person's run is never gated.
func TestGateSkipsScheduled(t *testing.T) {
	m, _ := newAuto(t, Auto{Gate: Gate{Mode: GateFixed, Kbps: 1000}})
	m.edit(lsOnly)
	m.links.mu.Lock()
	m.links.step = 3_000_000 // 3 MB per reading over 3 s: 8000 kb/s
	m.links.mu.Unlock()
	m.r.Start()
	m.passGate(2*time.Minute, time.Minute)
	rows := m.rows()
	if len(rows) != 1 || rows[0].Status != statusSkipped || str(rows[0].ReasonCode) != string(ReasonTrafficGated) || len(m.ls.calls()) != 0 {
		t.Fatalf("rows %s", engines(rows))
	}
	g := m.r.Status().Gate
	if !g.Gated || g.RateKbps != 8000 || g.ThresholdKbps != 1000 || g.GatedTotal != 1 {
		t.Fatalf("gate %+v", g)
	}
	m.links.mu.Lock()
	m.links.step = 100
	m.links.mu.Unlock()
	m.passGate(6*time.Minute, time.Minute) // the held start's retry on a quiet line
	if n := len(m.ls.calls()); n != 1 {
		t.Fatalf("%d LibreSpeed runs, want the quiet retry", n)
	}
	m.links.mu.Lock()
	m.links.step = 3_000_000
	m.links.mu.Unlock()
	id, _, err := m.r.SubmitEngine(budget.OriginWeb, "librespeed")
	if err != nil {
		t.Fatal(err)
	}
	if v := m.waitJob(id); v.Outcome != outcomeOK || len(m.ls.calls()) != 2 {
		t.Fatalf("person's run on a busy line %+v", v)
	}
}

// AUTO-2: counters that cannot be read gate nothing.
func TestGateUnreadableRuns(t *testing.T) {
	m, _ := newAuto(t, Auto{Gate: Gate{Mode: GateFixed, Kbps: 1000}})
	m.edit(lsOnly)
	m.links.mu.Lock()
	m.links.readErr = true
	m.links.mu.Unlock()
	m.r.Start()
	m.passGate(2*time.Minute, time.Minute)
	if g := m.r.Status().Gate; len(m.ls.calls()) != 1 || !g.Unreadable || g.Gated {
		t.Fatalf("runs %d gate %+v", len(m.ls.calls()), g)
	}
}

// AUTO-3: a scheduled iPerf3 run fails over to the next server and rotates its first server.
func TestFleetFailoverAndRotation(t *testing.T) {
	m, _ := newAuto(t, Auto{})
	m.edit(func(c *speedconf.Settings) {
		c.Speedtest.AutomatedEngine = schema.SpeedtestAutomatedEngineIperf3
		c.Speedtest.Iperf3IntervalMin = 0
		c.Iperf.ExtraServers = []string{"192.0.2.11:5201", "192.0.2.12:5201"}
	})
	m.eng.set(func(_ context.Context, req speed.Request) speed.Result {
		if req.Target.Host == testServer {
			return speed.Result{Reason: speed.ReasonServerUnreachable}
		}
		return okResult()
	})
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	first := hosts(m.eng.calls())
	if len(first) != 2 || first[0] != testServer || first[1] != "192.0.2.11" {
		t.Fatalf("first job's servers %v", first)
	}
	m.pass(61*time.Minute, time.Minute)
	second := hosts(m.eng.calls())[2:]
	if len(second) != 1 || second[0] != "192.0.2.11" {
		t.Fatalf("second job's servers %v", second)
	}
}

func hosts(reqs []speed.Request) []string {
	var out []string
	for _, r := range reqs {
		out = append(out, r.Target.Host)
	}
	return out
}

// AUTO-3: "test this server now" runs that one server; a server that is not configured is
// refused before anything is dialled.
func TestSubmitIperfServer(t *testing.T) {
	m, _ := newAuto(t, Auto{})
	m.edit(func(c *speedconf.Settings) { c.Iperf.ExtraServers = []string{"192.0.2.11:5202"} })
	for _, bad := range []string{"192.0.2.99:5201", "192.0.2.11", "evil.example:5202", "192.0.2.11:5202\n", ""} {
		if _, _, err := m.r.SubmitIperfServer(budget.OriginWeb, bad); !errors.Is(err, ErrServerNotListed) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, _, err := m.r.SubmitIperfServer(budget.OriginScheduled, "192.0.2.11:5202"); err == nil {
		t.Error("a scheduled origin was taken")
	}
	id, _, err := m.r.SubmitIperfServer(budget.OriginWeb, "192.0.2.11:5202")
	if err != nil {
		t.Fatal(err)
	}
	m.waitJob(id)
	calls := m.eng.calls()
	if len(calls) != 1 || calls[0].Target.Host != "192.0.2.11" || calls[0].Target.Port != 5202 {
		t.Fatalf("calls %+v", calls)
	}
}

// AUTO-4: a scheduled plan never takes Ookla more often than OoklaSafeMin; under cron the
// other engines' intervals are not applied.
func TestOoklaSafePlan(t *testing.T) {
	st := speedconf.Speedtest{OoklaIntervalMin: 15, Iperf3IntervalMin: 30, CloudflareIntervalMin: 45}
	if got := cronPlan(st, false); got.OoklaIntervalMin != OoklaSafeMin || got.Iperf3IntervalMin != 30 {
		t.Fatalf("intervals: %+v", got)
	}
	if got := cronPlan(st, true); got.OoklaIntervalMin != OoklaSafeMin || got.Iperf3IntervalMin != 0 || got.CloudflareIntervalMin != 0 {
		t.Fatalf("cron: %+v", got)
	}
	st.OoklaIntervalMin = 180
	if got := cronPlan(st, true); got.OoklaIntervalMin != 180 {
		t.Fatalf("a longer Ookla interval was shortened: %d", got.OoklaIntervalMin)
	}
}

// LOGFIX 6: the gate's wait, its outcome and the rates are logged, and its state shows; before,
// the only trace was the skipped row.
func TestGateLogsAndState(t *testing.T) {
	m, _ := newAuto(t, Auto{Gate: Gate{Mode: GateFixed, Kbps: 1000}})
	m.edit(lsOnly)
	m.links.mu.Lock()
	m.links.step = 3_000_000
	m.links.mu.Unlock()
	m.r.Start()
	m.passGate(2*time.Minute, time.Minute)
	if g := m.r.Status().Gate; g.State != GateStateBusy || g.LastGatedTS == 0 {
		t.Fatalf("gate %+v", g)
	}
	m.links.mu.Lock()
	m.links.step = 100
	m.links.mu.Unlock()
	m.passGate(6*time.Minute, time.Minute)
	if g := m.r.Status().Gate; g.State != GateStateIdle {
		t.Fatalf("gate %+v", g)
	}
	lines, _ := m.r.TakeLog()
	seen := map[string]LogLine{}
	for _, l := range lines {
		seen[l.Event] = l
	}
	for _, ev := range []string{"gate_wait_start", "gate_busy_skip", "gate_idle"} {
		if _, ok := seen[ev]; !ok {
			t.Fatalf("no %s in %+v", ev, lines)
		}
	}
	if v := seen["gate_busy_skip"].Values; len(v) != 4 || v[1].Value != int64(8000) || v[2].Value != int64(1000) || v[3].Value != "librespeed" {
		t.Fatalf("busy values %+v", v)
	}
}

func TestBudgetExhaustedSkipsGateAndBacksOff(t *testing.T) {
	m, _ := newAuto(t, Auto{Gate: Gate{Mode: GateFixed, Kbps: 1000}})
	m.edit(func(c *speedconf.Settings) { c.Speedtest.DailyDataLimitMB = 1 })
	_ = m.store.Store.AddUsage("wan0", 1_000_000)
	m.r.Start()
	m.pass(time.Minute, time.Minute)
	if st := m.r.Status(); st.Sched.Last != schedHeld || st.Sched.LastReason != "daily_limit_reached" || st.Sched.NextIn != time.Hour || st.Gate.Known {
		t.Fatalf("held=%+v gate=%+v", st.Sched, st.Gate)
	}
	lines, _ := m.r.TakeLog()
	for _, l := range lines {
		if l.Event == "gate_wait_start" || l.Event == "gate_idle" {
			t.Fatalf("traffic gate ran while budget exhausted: %+v", lines)
		}
	}
	m.pass(30*time.Minute, 5*time.Minute)
	if extra, _ := m.r.TakeLog(); len(extra) != 0 {
		t.Fatalf("unexpected retry spam during backoff: %+v", extra)
	}
	if st := m.r.Status(); st.Sched.NextIn != 30*time.Minute || st.Sched.Skips[holdIndex(sched.HoldDailyLimit)] != 1 {
		t.Fatalf("unexpected backoff status: %+v", st.Sched)
	}
	m.edit(func(c *speedconf.Settings) { c.Speedtest.DailyDataLimitMB = 100; c.Sum++ })
	m.passGate(6*time.Minute, 5*time.Minute)
	if st := m.r.Status(); st.Sched.Runs != 1 || !st.Gate.Known {
		t.Fatalf("did not resume after limit raise: sched=%+v gate=%+v", st.Sched, st.Gate)
	}
}

func TestBudgetHoldWakesAtUTCMidnight(t *testing.T) {
	clk := tclock.New(time.Date(2026, 11, 23, 23, 55, 0, 0, time.UTC), time.UTC)
	st, err := speedstore.Open(speedstore.Options{Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, clk: clk, eng: &fakeEngine{}, links: &fakeLinks{step: 100}, store: &testStore{Store: st}, conf: defaults(t), line: "up", sync: true}
	multiDefaults(&f.conf)
	f.conf.Speedtest.DailyDataLimitMB = 5
	_ = st.AddUsage("wan0", 5_000_000)
	m := &multi{fixture: f, ls: &httpEngine{}}
	r, err := New(Options{Clock: clk, Engine: f.eng, GeneralOptions: GeneralOptions{Engines: []EngineMaker{m.maker()}, Lookup: m.lookup},
		EngineVersion: "m09a.1", Store: f.store, Settings: f.settings, Links: f.links, Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("no dial")
		}, Line: f.lineState, Synced: f.synced, FirstDelay: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	t.Cleanup(r.Close)
	r.Start()
	f.pass(time.Minute, time.Minute)
	if s := r.Status().Sched; s.NextIn != time.Hour || s.Runs != 0 {
		t.Fatalf("before midnight: %+v", s)
	}
	f.pass(6*time.Minute, 5*time.Minute)
	if s := r.Status().Sched; s.Runs != 1 {
		t.Fatalf("did not wake after UTC midnight: %+v", s)
	}
}
