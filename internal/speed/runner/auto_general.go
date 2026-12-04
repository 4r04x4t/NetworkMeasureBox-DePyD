//go:build !router

package runner

import (
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed/cron"
	"nmb/internal/speed/sched"
)

// The general build's measurement automation (package AUTO; Python's "Measurement Automation &
// Server Fleet", speed/scheduler.py@ad3758c, probe/traffic_gate.py@ad3758c, anti_ban.py@ad3758c):
// a cron schedule beside the engines' intervals, the traffic gate of scheduled runs and Ookla's
// safe interval. The router build links none of it (general_router.go: no hook does anything).

// Auto are the automation settings the speed reader does not type (fulld reads them from root's
// nmb.conf and the box settings file at every evaluation).
type Auto struct {
	// Cron is speedtest.schedule_cron when it is set; "" runs the engines' intervals.
	Cron string
	Gate Gate
}

// The gate's modes (traffic_gate.mode).
const (
	GatePercent = "percent"
	GateFixed   = "fixed"
)

// Gate is the traffic gate (traffic_gate.*, aliases [speedtest] idle_threshold_*): a scheduled
// run is skipped while the default route's link carries more than the threshold.
type Gate struct {
	Mode    string  // GatePercent, GateFixed; "" is off
	Percent float64 // of the contracted download (isp.contract_down_mbps)
	Kbps    int64   // the fixed threshold, and percent's without a contract
	// ContractDownMbps is isp.contract_down_mbps; 0 is not known.
	ContractDownMbps float64
}

// OoklaSafeMin is the least time between two scheduled Ookla runs (Python OOKLA_SAFE_INTERVAL_SEC):
// Ookla blocks a box that tests more often.
const OoklaSafeMin = 60

// cronGrace is how late a due cron tick may still start (a wake from sleep, a held start); a tick
// missed by more is dropped and the next one waited for.
const cronGrace = 10 * time.Minute

// maxMissed bounds the walk over ticks missed while the box slept.
const maxMissed = 100_000

// cronState is the cron schedule's part of the runner; r.mu guards it.
type cronState struct {
	on     bool
	expr   string
	next   time.Time // the next tick (local); zero: work it out
	missed uint64
}

// autoOf is the automation settings now; none without Options.Auto.
func (r *Runner) autoOf() Auto {
	if r.o.Auto == nil {
		return Auto{}
	}
	return r.o.Auto()
}

// cronOn reports whether the schedule runs on cron ticks (for the plan: no engine interval).
func (r *Runner) cronOn() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gen.cron.on
}

// cronStep is the evaluation of a cron schedule (the interval schedule's evaluate otherwise): it
// reports false when no cron expression is set.
func (r *Runner) cronStep(c sched.Config, conf *speedconf.Settings, synced bool, now clock.Mono) (time.Duration, bool) {
	expr := r.autoOf().Cron
	spec, err := cron.Parse(expr)
	r.mu.Lock()
	cs := &r.gen.cron
	cs.on = expr != ""
	if cs.expr != expr {
		cs.expr, cs.next = expr, time.Time{}
	}
	r.mu.Unlock()
	if expr == "" {
		return 0, false
	}
	if err != nil && c.State == sched.StateWaiting {
		c.State, c.Key, c.Issue, c.Line = sched.StateRefused, "speedtest.schedule_cron", "cron", 0
	}
	_, armed, settled := r.arm(c, synced, now, readKey{string(conf.State), conf.Reason, conf.Sum})
	if !armed {
		return sched.Recheck, true
	}
	if !synced { // a wall-clock schedule needs a set clock
		r.hold(sched.HoldClockUnsync, now, sched.Recheck)
		return sched.Recheck, true
	}
	wall := r.localWall()
	next, ok := r.cronNext(spec, wall)
	if !ok {
		r.mu.Lock()
		r.sched.dueKnown = false
		r.mu.Unlock()
		return sched.Recheck, true
	}
	if wall.Before(next) {
		r.mu.Lock()
		r.sched.due, r.sched.dueKnown = now.Add(next.Sub(wall)), true
		r.mu.Unlock()
		return min(next.Sub(wall), sched.Recheck), true
	}
	if late := wall.Sub(lastMissed(spec, next, wall)); late > cronGrace {
		r.dropTicks(spec, wall)
		return 0, true
	}
	if !settled {
		return settle, true
	}
	return r.cronRun(c, conf, spec, now), true
}

// cronNext is the next tick: worked out again when unknown, and when the clock stepped back so
// that an earlier tick comes first.
func (r *Runner) cronNext(spec cron.Spec, wall time.Time) (time.Time, bool) {
	fresh, ok := spec.Next(wall, wall.Location())
	r.mu.Lock()
	defer r.mu.Unlock()
	cs := &r.gen.cron
	if cs.next.IsZero() || ok && fresh.Before(cs.next) {
		if !ok {
			return time.Time{}, false
		}
		cs.next = fresh
	}
	return cs.next, true
}

// lastMissed is the newest tick at or before wall from next on (next itself when it is the one).
func lastMissed(spec cron.Spec, next, wall time.Time) time.Time {
	last := next
	for i := 0; i < maxMissed; i++ {
		n, ok := spec.Next(last, wall.Location())
		if !ok || n.After(wall) {
			break
		}
		last = n
	}
	return last
}

// dropTicks drops the ticks missed by more than cronGrace (the box slept, or the clock stepped
// forward): one log line, no row, the next tick after now.
func (r *Runner) dropTicks(spec cron.Spec, wall time.Time) {
	next, _ := spec.Next(wall, wall.Location())
	r.mu.Lock()
	r.gen.cron.next, r.gen.cron.missed = next, r.gen.cron.missed+1
	r.mu.Unlock()
	r.logq.add(logLine{level: levelInfo, event: "speed_sched_missed"})
}

// cronRun judges and runs a due tick. A held start is tried again within cronGrace; a job that
// ran, or reached no engine (the gate, a cap), uses the tick.
func (r *Runner) cronRun(c sched.Config, conf *speedconf.Settings, spec cron.Spec, now clock.Mono) time.Duration {
	held, waiting := r.lock.state()
	in := sched.Inputs{Line: r.line(), Busy: held != 0 || waiting > 0 || r.heavyBusy(), Synced: true}
	if c.Quiet.Set {
		in.Minute = sched.MinuteOf(r.localWall())
	}
	if h := sched.Judge(c, in); h != sched.HoldNone {
		r.hold(h, now, sched.Recheck)
		return sched.Recheck
	}
	if !r.emptyPlan(conf) && r.scheduled(c, conf, now) == jobBusy {
		r.hold(sched.HoldBusy, now, sched.Recheck)
		return sched.Recheck
	}
	wall := r.localWall()
	next, _ := spec.Next(wall, wall.Location())
	r.mu.Lock()
	r.gen.cron.next = next
	r.mu.Unlock()
	return 0
}

// cronPlan is the scheduled plan's view of the engines' intervals: under cron every engine of
// the plan runs at each tick; Ookla never more often than OoklaSafeMin in either schedule.
func cronPlan(st speedconf.Speedtest, cronOn bool) speedconf.Speedtest {
	if cronOn {
		st.Iperf3IntervalMin, st.CloudflareIntervalMin, st.FastcomIntervalMin, st.RTRIntervalMin = 0, 0, 0, 0
		st.LibreSpeed.IntervalMin = 0
	}
	st.OoklaIntervalMin = max(st.OoklaIntervalMin, OoklaSafeMin)
	return st
}
