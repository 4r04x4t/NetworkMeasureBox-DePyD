package routerd

import (
	"nmb/internal/ipc"
	"nmb/internal/speed/runner"
	"nmb/internal/status"
)

// The speed-test runner in the daemon (package M-04a, brief M-04a R3-R6, R13, D17, D18): made
// once the store is open, started with the daemon, its verbs speed.run, speed.job and
// speed.stop for the root component only, its queued log lines written by the loop at each
// tick, its state in the status record, and closed before the store at the stop.

// startRunner makes and starts the runner when the profile gave an engine and the settings.
func (dm *daemon) startRunner(d SpeedDeps) {
	rd := d.Run
	if rd.Engine == nil || d.Config == nil || dm.speed.store == nil {
		return
	}
	r, err := runner.New(runner.Options{Clock: dm.clock, Engine: rd.Engine, EngineVersion: rd.EngineVersion,
		Store: dm.speed.store, Settings: d.Config, Links: rd.Links, Dial: rd.Dial, Resolve: rd.Resolve,
		FirstDelay: rd.FirstDelay})
	if err != nil {
		dm.log.emit(record{level: levelWarn, event: "speed_runner_failed", msg: "speed test runner not made"})
		return
	}
	dm.speed.run = r
	r.Start()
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

// stopRunner closes the runner (bounded) and writes its last lines.
func (dm *daemon) stopRunner() {
	if dm.speed.run == nil {
		return
	}
	dm.speed.run.Close()
	dm.runnerLog()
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
	if st.LastRunTS > 0 {
		add("speed_last_run_ts", st.LastRunTS)
	}
	if st.NextRunTS > 0 {
		add("speed_next_run_ts", st.NextRunTS)
	}
	if !st.Last {
		return m
	}
	add("speed_last_ts", st.LastTS)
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
