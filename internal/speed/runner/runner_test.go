package runner

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/sched"
	"nmb/internal/speedstore"
	"nmb/internal/testbed/tier"
)

// M04A-R4, R7, R14: a person's run is one ok row with the engine's values, the runner's facts,
// NULL where no producer exists, and the engine got the plan, a literal and an unlimited budget.
func TestPersonRunStoresOneRow(t *testing.T) {
	f := newFixture(t)
	v := f.person()
	if v.Outcome != outcomeOK || len(v.Rows) != 1 || !v.Rows[0].Stored || len(f.rows()) != 1 {
		t.Fatalf("job %+v, rows %+v", v, f.rows())
	}
	r := f.rows()[0]
	for name, ok := range map[string]bool{
		"status ok": r.Status == "ok", "trigger manual": r.Trigger == "manual", "engine iperf3": r.Engine == "iperf3",
		"no reason": r.ReasonCode == nil, "down rate": eq(r.DownBps, 91_200_000), "up rate": eq(r.UpBps, 40_400_000),
		"cycle_ts at or before ts": r.CycleTS != nil && *r.CycleTS <= r.TS, "duration": r.DurationMs != nil,
		"server_host": str(r.ServerHost) == testServer, "engine_version": str(r.EngineVersion) == "m09a.1",
		"bytes_down": eq(r.BytesDown, 1_000_000), "streams_down": r.StreamsDown != nil,
	} {
		if !ok {
			t.Errorf("%s: row %+v", name, r)
		}
	}
	checkNulls(t, r)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(str(r.RawJSON)), &raw); err != nil || raw["runner"] == nil || raw["tries"] == nil {
		t.Errorf("raw %s", str(r.RawJSON))
	}
	checkRequest(t, f.eng.calls()[0])
}

func eq(p *int64, v int64) bool { return p != nil && *p == v }

// checkNulls: the columns of packages that are not built are NULL (M04A-R14).
func checkNulls(t *testing.T, r speedstore.Row) {
	t.Helper()
	for col, isNull := range map[string]bool{"gate_visible": r.GateVisible == nil, "gate_peak_kbps": r.GatePeakKbps == nil,
		"box_mode": r.BoxMode == nil, "uplink_kind": r.UplinkKind == nil, "isp_path": r.ISPPath == nil,
		"setup_source": r.SetupSource == nil, "bufferbloat_grade": r.BufferbloatGrade == nil, "client_ip": r.ClientIP == nil,
		"connection_type": r.ConnectionType == nil, "isp_name": r.ISPName == nil, "cpu_peak_pct": r.CPUPeakPct == nil,
		"box_uid": r.BoxUID == nil, "bound_iface": r.BoundIface == nil, "bound_ip": r.BoundIP == nil,
		"nmb_version": r.NMBVersion == nil, "ping_us": r.PingUs == nil, "loss_pct": r.LossPct == nil} {
		if !isNull {
			t.Errorf("%s is not NULL", col)
		}
	}
}

// checkRequest: the engine got the plan of the settings, a literal and an unlimited budget.
func checkRequest(t *testing.T, req speed.Request) {
	t.Helper()
	for name, ok := range map[string]bool{"decided": req.Budget.Decided, "unlimited": req.Budget.Unlimited,
		"host": req.Target.Host == testServer, "port": req.Target.Port == 5201, "trigger": req.Trigger == speed.TriggerPerson,
		"direction": req.Plan.Direction == speed.DirectionBoth, "streams": req.Plan.Streams == 4,
		"duration": req.Plan.Duration == 3*time.Second, "link": req.Link.Name == "wan0", "meter": req.Meter != nil} {
		if !ok {
			t.Errorf("request %s: %+v", name, req)
		}
	}
}

// M04A-R2, D3; M04B-R2: no server: a person's run is refused, the schedule is not_configured and
// starts nothing: no job, no row, no result.
func TestNoServerNoRow(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Iperf.TargetHost = "" })
	if _, _, err := f.r.Submit(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Submit: %v", err)
	}
	f.r.Start()
	f.pass(3*time.Hour, 5*time.Minute)
	st := f.r.Status()
	if n := len(f.rows()); n != 0 || len(f.eng.calls()) != 0 || st.Last || st.Sched.State != sched.StateNotConfigured || st.Sched.NextKnown {
		t.Errorf("%d rows, %d engine runs, status %+v", n, len(f.eng.calls()), st)
	}
}

// advance moves the fake clock once the schedule's timer is in place.
func (f *fixture) advance(d time.Duration) {
	f.t.Helper()
	if err := f.clk.BlockUntilPending(1, 0); err != nil {
		f.t.Fatal(err)
	}
	f.clk.Advance(d)
}

// idle waits until the schedule sleeps on its one timer and no job runs. It has one real deadline
// for the fixture's whole test (a test of many steps under QEMU user mode takes long): it only
// ends a hung test.
func (f *fixture) idle() {
	f.t.Helper()
	if f.limit == nil {
		f.limit = tier.RealDeadline(f.t, 10*time.Minute).Done()
	}
	for {
		// The timer count is read before the status too: read only after it, a status taken
		// while the fired timer's evaluation had not yet begun its job, with the count then taken
		// during the job (its deadline pending), looked idle and the step went on with no row
		// (gate INT-2, run A, "1 rows at the second due time"). A count of one before the status
		// means the schedule's timer is armed again or a job holds its state "running".
		before := f.clk.Pending()
		st := f.r.Status()
		if before == 1 && f.clk.Pending() == 1 && !st.Running && st.Sched.State != sched.StateRunning {
			return
		}
		select {
		case <-f.limit:
			f.t.Fatalf("the schedule never slept: %d timers, status %+v", f.clk.Pending(), st)
		default:
			runtime.Gosched()
		}
	}
}

// pass moves the fake clock by d in steps, letting the schedule finish what each step made due.
func (f *fixture) pass(d, step time.Duration) {
	f.t.Helper()
	for d > 0 {
		f.idle()
		s := min(step, d)
		f.clk.Advance(s)
		d -= s
	}
	f.idle()
}

// M04A-R2: the servers in order, duplicates and bad items dropped, at most eight.
func TestServersOf(t *testing.T) {
	c := speedconf.Iperf{TargetHost: "192.0.2.1", TargetPort: 5201,
		ExtraServers: []string{"192.0.2.1:5201", "[2001:db8::1]:5202", "bad", "192.0.2.3:0"}}
	for i := range 10 {
		c.ExtraServers = append(c.ExtraServers, "192.0.2.9:"+string(rune('1'+i%9))+"000")
	}
	got := serversOf(c)
	if len(got) != maxServers || got[0] != (server{"192.0.2.1", 5201}) || got[1] != (server{"2001:db8::1", 5202}) {
		t.Errorf("servers %v", got)
	}
}

// M04A-R2 (O-8): the direction model.
func TestPlanOf(t *testing.T) {
	for _, tc := range []struct {
		c    speedconf.Iperf
		want speed.Direction
	}{
		{speedconf.Iperf{AutoDirection: schema.IperfAutoDirectionBoth}, speed.DirectionBoth},
		{speedconf.Iperf{AutoDirection: schema.IperfAutoDirectionDownload, Reverse: true}, speed.DirectionDown},
		{speedconf.Iperf{AutoDirection: schema.IperfAutoDirectionUpload}, speed.DirectionUp},
		{speedconf.Iperf{AutoDirection: schema.IperfAutoDirectionUpload, Bidir: true}, speed.DirectionBidir},
	} {
		if got := planOf(tc.c).Direction; got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.c, got, tc.want)
		}
	}
	if p := planOf(speedconf.Iperf{Protocol: schema.IperfProtocolUDP, Parallel: 2, Duration: 5}); p.Protocol != speed.ProtocolUDP ||
		p.Streams != 2 || p.Duration != 5*time.Second {
		t.Errorf("plan %+v", p)
	}
}

// M04A-R3, M04B-R3, R14: the due time is base + interval on the monotonic clock, base the last
// job's start; the interval is the settings' of now (0 is the hour), and a change is taken at the
// next evaluation, not at the next job.
func TestScheduleInterval(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Speedtest.Iperf3IntervalMin = 0 })
	f.r.Start()
	if st := f.r.Status(); st.NextRunTS != testStart().Add(time.Minute).UnixMilli() || st.IntervalS != 3600 || st.Sched.NextIn != time.Minute {
		t.Fatalf("before the first job: %+v", st)
	}
	f.pass(time.Minute, time.Minute)
	if len(f.rows()) != 1 {
		t.Fatalf("%d rows after the first wait", len(f.rows()))
	}
	if r := f.rows()[0]; r.Trigger != "schedule" || f.eng.calls()[0].Trigger != speed.TriggerScheduled {
		t.Errorf("trigger %s", r.Trigger)
	}
	if st := f.r.Status(); st.LastRunTS != testStart().Add(time.Minute).UnixMilli() || st.Sched.NextIn != time.Hour || st.Sched.Runs != 1 {
		t.Errorf("after the first job: %+v", st)
	}
	f.edit(func(c *speedconf.Settings) { c.Speedtest.Iperf3IntervalMin = 30 })
	f.pass(5*time.Minute, 5*time.Minute) // the settings are looked at again within sched.Recheck
	if st := f.r.Status(); st.IntervalS != 1800 || st.Sched.NextIn != 25*time.Minute {
		t.Fatalf("the changed interval: %+v", st)
	}
	f.pass(25*time.Minute-time.Second, 5*time.Minute)
	if len(f.rows()) != 1 {
		t.Fatal("a job before its time")
	}
	f.pass(time.Second, time.Second)
	if len(f.rows()) != 2 {
		t.Fatalf("%d rows at the second due time", len(f.rows()))
	}
	if st := f.r.Status(); st.NextRunTS != testStart().Add(61*time.Minute).UnixMilli() {
		t.Errorf("next %d", st.NextRunTS)
	}
}

// block makes the engine wait until release is closed or its context ends; it reports each start.
func block(f *fixture) (started chan struct{}, release chan struct{}) {
	started, release = make(chan struct{}, 16), make(chan struct{})
	f.eng.set(func(ctx context.Context, _ speed.Request) speed.Result {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return okResult()
	})
	return started, release
}

// M04A-R5: waiting jobs run in their order; a fifth waiter is refused.
func TestQueueOrderAndBound(t *testing.T) {
	f := newFixture(t)
	started, release := block(f)
	first, _, _ := f.r.Submit()
	<-started
	var ids []int64
	for range maxWaiters {
		id, queued, err := f.r.Submit()
		if err != nil || !queued {
			t.Fatalf("waiter: %v %v", queued, err)
		}
		ids = append(ids, id)
	}
	if _, _, err := f.r.Submit(); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("fifth waiter: %v", err)
	}
	if st := f.r.Status(); st.Waiting != maxWaiters {
		t.Errorf("waiting %d", st.Waiting)
	}
	close(release)
	f.waitJob(first)
	for _, id := range ids {
		f.waitJob(id)
	}
	rows := f.rows()
	if len(rows) != 1+maxWaiters {
		t.Fatalf("%d rows", len(rows))
	}
	for i := 1; i < len(rows); i++ {
		if *rows[i].CycleTS < *rows[i-1].CycleTS || rows[i].ID <= rows[i-1].ID {
			t.Errorf("rows out of order: %d then %d", rows[i-1].ID, rows[i].ID)
		}
	}
}

// M04A-R5: a person's job waits at most 600 s, then one busy row.
func TestWaitTimesOut(t *testing.T) {
	f := newFixture(t)
	// a deadline past the wait: with both directions a 60 s run's deadline (about 250 s) came
	// before personWait, so the one Advance ended the first job too, its lock could be handed to
	// the waiter in the same instant as its timer fired, and the second job then ran (and
	// blocked) instead of ending busy (hung 10 s under load, -race)
	f.edit(func(c *speedconf.Settings) { c.Iperf.Duration = 200 })
	started, release := block(f)
	defer close(release)
	if _, _, err := f.r.Submit(); err != nil {
		t.Fatal(err)
	}
	<-started
	id, queued, _ := f.r.Submit()
	if !queued {
		t.Fatal("not queued")
	}
	if err := f.clk.BlockUntilPending(3, 0); err != nil {
		t.Fatal(err)
	}
	if d := deadlineOf(planOf(f.settings().Iperf)); d <= personWait {
		t.Fatalf("the run's deadline %v does not outlast the wait %v", d, personWait)
	}
	f.clk.Advance(personWait)
	v := f.waitJob(id)
	if v.Outcome != outcomeSkipped || len(v.Rows) != 1 || v.Rows[0].ReasonCode != "busy" || !v.Rows[0].Stored {
		t.Errorf("job %+v", v)
	}
}

// M04A-R6: a stop during a run aborts it: no value, no bytes, the cause; the next server is not
// run, the bytes are still counted.
func TestCancelAbortsTheRun(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Iperf.ExtraServers = []string{"192.0.2.11:5201"} })
	started, release := block(f)
	defer close(release)
	id, _, _ := f.r.Submit()
	<-started
	if got := f.r.Stop(0); len(got) != 1 || got[0] != id {
		t.Fatalf("stopped %v", got)
	}
	v := f.waitJob(id)
	if len(v.Rows) != 1 || v.Rows[0].Status != statusSkipped || v.Rows[0].ReasonCode != "cancelled" {
		t.Fatalf("job %+v", v)
	}
	r := f.rows()[0]
	if r.DownBps != nil || r.UpBps != nil || r.BytesDown != nil || r.StreamsDown != nil || str(r.ReasonCode) != "cancelled" {
		t.Errorf("aborted row %+v", r)
	}
	if len(f.eng.calls()) != 1 || len(f.store.adds()) != 1 || f.store.adds()[0] != 1_500_000 {
		t.Errorf("engine runs %d, usage %v", len(f.eng.calls()), f.store.adds())
	}
}

// M04A-R6: the daemon's stop aborts the running job with the cause shutdown.
func TestShutdownAbortsTheRun(t *testing.T) {
	f := newFixture(t)
	started, release := block(f)
	defer close(release)
	id, _, _ := f.r.Submit()
	<-started
	f.r.Close()
	v := f.waitJob(id)
	if len(v.Rows) != 1 || v.Rows[0].ReasonCode != "shutdown" {
		t.Errorf("job %+v", v)
	}
	if _, _, err := f.r.Submit(); !errors.Is(err, ErrClosed) {
		t.Errorf("Submit after Close: %v", err)
	}
}

// M04A-R6, D14: an engine that runs past its deadline is aborted with cycle_deadline.
func TestEngineDeadline(t *testing.T) {
	f := newFixture(t)
	started, release := block(f)
	defer close(release)
	id, _, _ := f.r.Submit()
	<-started
	if err := f.clk.BlockUntilPending(2, 0); err != nil {
		t.Fatal(err)
	}
	f.clk.Advance(deadlineOf(planOf(f.settings().Iperf)))
	v := f.waitJob(id)
	if len(v.Rows) != 1 || v.Rows[0].ReasonCode != "cycle_deadline" {
		t.Errorf("job %+v", v)
	}
}

// M04A-R7 (M-04 3.6.1, 3.6.4): status and reason of each engine outcome, for both classes.
func TestRowStatuses(t *testing.T) {
	partial := okResult()
	partial.Reason, partial.UpBps = speed.ReasonPartial, nil
	failedWithValue := okResult()
	failedWithValue.Reason = speed.ReasonProtocolError
	for _, tc := range []struct {
		name          string
		res           speed.Result
		person        bool
		status, code  string
		stored, value bool
	}{
		{"ok", okResult(), true, "ok", "", true, true},
		{"partial keeps the download", partial, true, "error", "partial", true, true},
		{"a failure keeps no value", failedWithValue, true, "error", "protocol_error", true, false},
		{"budget before any value", speed.Result{Reason: speed.ReasonDataBudget}, false, "skipped_busy", "data_budget_reached", true, false},
		{"unreachable, scheduled: no row", speed.Result{Reason: speed.ReasonServerUnreachable}, false, "not_run", "server_unreachable", false, false},
		{"busy server, scheduled: no row", speed.Result{Reason: speed.ReasonServerBusy}, false, "not_run", "server_busy", false, false},
		{"unreachable, person: a row", speed.Result{Reason: speed.ReasonServerUnreachable}, true, "error", "server_unreachable", true, false},
		{"plan refused", speed.Result{Reason: speed.ReasonPlanRefused}, true, "error", "plan_refused", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.eng.set(func(context.Context, speed.Request) speed.Result { return tc.res })
			s := f.runOne(tc.person)
			if s.Status != tc.status || s.ReasonCode != tc.code || s.Stored != tc.stored {
				t.Fatalf("summary %+v", s)
			}
			checkStored(t, f.rows(), tc.stored, tc.value)
		})
	}
}

// checkStored: a row only when stored, with a download value only when one was kept.
func checkStored(t *testing.T, rows []speedstore.Row, stored, value bool) {
	t.Helper()
	switch {
	case !stored && len(rows) != 0:
		t.Errorf("a row: %+v", rows)
	case stored && (len(rows) != 1 || (rows[0].DownBps != nil) != value):
		t.Errorf("rows %+v, want a value %v", rows, value)
	}
}

// runOne runs one job of the class and gives its one summary.
func (f *fixture) runOne(person bool) RowSummary {
	f.t.Helper()
	if person {
		v := f.person()
		return v.Rows[0]
	}
	f.r.Start()
	f.advance(time.Minute)
	var s RowSummary
	eventually(f.t, "the scheduled job", func() bool {
		v, ok := f.r.jobOf(1)
		if ok && v.State == jobDone && len(v.Rows) > 0 {
			s = v.Rows[0]
			return true
		}
		return false
	})
	return s
}

// M04A-R6 (M-04 3.6.3): an engine error or panic is an engine_error row; the next server runs.
func TestEngineErrorAndPanic(t *testing.T) {
	for _, panics := range []bool{false, true} {
		f := newFixture(t)
		f.edit(func(c *speedconf.Settings) { c.Iperf.ExtraServers = []string{"192.0.2.11:5201"} })
		f.eng.err, f.eng.panics = errors.New("no dial"), panics
		v := f.person()
		if len(v.Rows) != 2 || v.Rows[0].ReasonCode != "engine_error" || v.Rows[1].ReasonCode != "engine_error" {
			t.Errorf("panics %v: %+v", panics, v)
		}
	}
}
