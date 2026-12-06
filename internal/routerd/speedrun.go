package routerd

import (
	"math"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/speed/runner"
	"nmb/internal/speed/sched"
	"nmb/internal/status"
)

// The speed-test runner in the daemon (package M-04a, brief M-04a R3-R6, R13, D17, D18): made
// once the store is open, started with the daemon, its verbs speed.run, speed.job and
// speed.stop for the root component only, its queued log lines written by the loop at each
// tick, its state in the status record, and closed before the store at the stop.

// startRunner makes and starts the runner when the profile gave an engine and the settings.
func (dm *daemon) startRunner(d SpeedDeps) {
	rd := d.Run
	if !rd.hasEngine() || d.Config == nil || dm.speed.store == nil {
		return
	}
	r, err := runner.New(runner.Options{Clock: dm.clock, Engine: rd.Engine, GeneralOptions: rd.General, EngineVersion: rd.EngineVersion,
		Store: dm.runnerStore(), Settings: d.Config, Links: rd.Links, Dial: rd.Dial, Resolve: rd.Resolve,
		FirstDelay: rd.FirstDelay, Setup: rd.Setup, Line: dm.lineSource(rd), Synced: dm.clockSynced})
	if err != nil {
		dm.log.emit(record{level: levelWarn, event: "speed_runner_failed", msg: "speed test runner not made"})
		return
	}
	dm.speed.run = r
	r.Start()
}

// lineSource is where the schedule reads the line state (brief M-04b R5): the daemon's outage
// engine. Without one (no probe) the state is not known, and the schedule starts nothing.
func (dm *daemon) lineSource(rd RunDeps) func() string {
	if rd.line != nil {
		return rd.line
	}
	ow := dm.outage
	if ow == nil {
		return nil
	}
	return func() string {
		ow.mu.Lock()
		defer ow.mu.Unlock()
		return ow.det.LineState(dm.clock.Mono())
	}
}

// clockSynced is the clock's sync state for the schedule: a daemon that cannot ask the kernel
// does not know it, and not known is not synced (brief M-04b R9, D5).
func (dm *daemon) clockSynced() (synced, known bool) {
	if dm.synced == nil {
		return false, false
	}
	return dm.synced()
}

// runnerVerbs are the runner's verbs, each guarded like the status verb.
func (dm *daemon) runnerVerbs() []ipc.Verb {
	if dm.speed.run == nil {
		return nil
	}
	verbs := dm.speed.run.Verbs(ipc.Callers{Components: []string{RootComponent}})
	for i := range verbs {
		verbs[i].Handle = dm.status.guarded(verbs[i].Handle)
	}
	return verbs
}

// runnerLog writes the runner's queued lines (the logger is the loop's).
func (dm *daemon) runnerLog() {
	if dm.speed.run == nil {
		return
	}
	lines, dropped := dm.speed.run.TakeLog()
	for _, l := range lines {
		values := make([]kv, 0, len(l.Values))
		for _, v := range l.Values {
			values = append(values, kv{v.Key, v.Value})
		}
		dm.log.emit(record{level: l.Level, event: l.Event, msg: "speed test", values: values})
	}
	if dropped > 0 {
		dm.log.emit(record{level: levelWarn, event: "speed_log_dropped", msg: "speed test lines dropped",
			values: []kv{{"lines", dropped}}})
	}
}

// runnerDetails are the record's members of the runner (brief M-04a R13): codes and numbers.
func (dm *daemon) runnerDetails() []status.Member {
	if dm.speed.run == nil {
		return nil
	}
	st := dm.speed.run.Status()
	var m []status.Member
	add := func(name string, v any) { m = append(m, status.Member{Name: name, Value: v}) }
	state := "idle"
	if st.Running {
		state = "running"
	}
	add("speed_state", state)
	if st.Running {
		add("speed_job_id", st.JobID)
	}
	add("speed_waiting", int64(st.Waiting))
	add("speed_interval_s", st.IntervalS)
	m = append(m, engineDetails(st)...)
	if st.LastRunTS > 0 {
		add("speed_last_run_ts", st.LastRunTS)
	}
	if st.NextRunTS > 0 {
		add("speed_next_run_ts", st.NextRunTS)
	}
	m = append(m, schedDetails(st.Sched)...)
	if !st.Last {
		return m
	}
	if st.LastTS > 0 {
		add("speed_last_ts", st.LastTS)
	}
	add("speed_last_status", st.LastStatus)
	if st.LastReason != "" {
		add("speed_last_reason", st.LastReason)
	}
	if st.LastDown != nil {
		add("speed_last_down_bps", *st.LastDown)
	}
	if st.LastUp != nil {
		add("speed_last_up_bps", *st.LastUp)
	}
	if st.CPULimited != nil {
		add("speed_last_cpu_limited", *st.CPULimited)
	}
	add("speed_last_budget_after_window", st.BudgetAfter)
	return m
}

// schedDetails are the record's members of the schedule (brief M-04b R13): its state, why it is
// refused, the time to the next due start and the age of the last outcome (both from the
// monotonic clock), and the counters; a count of 0 and a fact that is not known are left out.
func schedDetails(sc runner.SchedStatus) []status.Member {
	if sc.State == "" {
		return nil
	}
	m := []status.Member{{Name: "speed_sched_state", Value: sc.State}}
	add := func(name string, v any) { m = append(m, status.Member{Name: name, Value: v}) }
	if sc.Reason != "" {
		add("speed_sched_reason", sc.Reason)
		if sc.Key != "" {
			add("speed_sched_key", sc.Key)
		}
		add("speed_sched_issue", sc.Issue)
		if sc.Line > 0 {
			add("speed_sched_line", int64(sc.Line))
		}
	}
	if sc.NextKnown {
		add("speed_sched_next_in_s", int64(sc.NextIn/time.Second))
	}
	if sc.Last != "" {
		add("speed_sched_last", sc.Last)
		if sc.LastReason != "" {
			add("speed_sched_last_reason", sc.LastReason)
		}
		add("speed_sched_last_age_s", int64(sc.LastAge/time.Second))
	}
	add("speed_sched_runs", int64(min(sc.Runs, math.MaxInt64))) // #nosec G115 -- bounded
	for i, h := range sched.Holds() {
		if n := sc.Skips[i]; n > 0 {
			add(skipMember(h), int64(min(n, math.MaxInt64))) // #nosec G115 -- bounded
		}
	}
	return m
}

// skipMember is the record's member of a hold's count. Its prefix is short enough that every
// hold fits a details member name (32 bytes): "speed_sched_skip_data_count_failed" did not, and
// the status record of a daemon with such a skip was never published again (FIX-clock).
func skipMember(h sched.Hold) string { return "speed_skip_" + string(h) }
