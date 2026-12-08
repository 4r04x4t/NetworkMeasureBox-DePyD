//go:build !router

package routerd

import (
	"math"
	"strings"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/runner"
	"nmb/internal/status"
)

// noteRemovedEngines: the general build runs every engine of mixed_engines.
func (dm *daemon) noteRemovedEngines(speedconf.Settings) {}

// The general build's engine set in the daemon (package M-04c, brief M-04c R9, R10).

// hasEngine: the runner is made with iPerf3 or an engine of the set.
func (rd RunDeps) hasEngine() bool { return rd.Engine != nil || len(rd.General.Engines) > 0 }

// engineDetails are the record's members of the engine set (R9): the codes in run order and
// the engine of the newest row; nothing for a runner without a set.
func engineDetails(st runner.Status) []status.Member {
	if len(st.Engines) == 0 {
		return nil
	}
	m := []status.Member{{Name: "speed_engines", Value: strings.Join(st.Engines, ",")}}
	if st.LastEngine != "" {
		m = append(m, status.Member{Name: "speed_last_engine", Value: st.LastEngine})
	}
	return append(m, autoDetails(st)...)
}

// autoDetails are the measurement automation's members (package AUTO): the cron expression the
// schedule runs on, the ticks dropped as missed, and the traffic gate's newest sample.
func autoDetails(st runner.Status) []status.Member {
	var m []status.Member
	add := func(name string, v any) { m = append(m, status.Member{Name: name, Value: v}) }
	if st.Cron != "" {
		add("speed_sched_cron", st.Cron)
	}
	if st.CronMissed > 0 {
		add("speed_sched_cron_missed", int64(min(st.CronMissed, math.MaxInt64))) // #nosec G115 -- bounded
	}
	if g := st.Gate; g.Known {
		add("speed_gate", g.State) // LOGFIX 6: waiting, idle, busy or unknown
		if g.LastGatedTS > 0 {
			add("speed_gate_last_skip_ts", g.LastGatedTS)
		}
		add("speed_gate_ts", g.TS)
		add("speed_gate_threshold_kbps", g.ThresholdKbps)
		add("speed_gate_basis", g.Basis)
		if !g.Unreadable {
			add("speed_gate_rate_kbps", g.RateKbps)
		}
		add("speed_gate_gated", g.Gated)
		add("speed_gate_gated_total", int64(min(g.GatedTotal, math.MaxInt64))) // #nosec G115 -- bounded
	}
	if st.OoklaGone != 0 {
		add("speed_ookla_server_gone", int64(st.OoklaGone)) // OOKLA-FAILOVER: the dashboard's note
	}
	return m
}
