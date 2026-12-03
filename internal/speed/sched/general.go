//go:build !router

package sched

import (
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed/general"
)

// The general build's schedule (package M-04c, brief M-04c section 11 B1, D3, Q1, Q2): several
// engines, one cycle. The router's ConfigOf, scheduleKeys and IntervalOf above stay as they are.

// maxCycle is the longest cycle: an engine with interval 0 runs every scheduled cycle, and a
// cycle is at most an hour (Python's default cron tick; owner decision Q2 until cron, M-15).
const maxCycle = 60 * time.Minute

// generalScheduleKeys are the keys whose refused value stops the general build's schedule: the
// router's five and the engine choice and the HTTP engines' intervals.
func generalScheduleKeys() [9][2]string {
	return [9][2]string{{"iperf", "automated_enabled"}, {"speedtest", "schedule_mode"}, {"speedtest", "iperf3_interval_min"},
		{"speedtest", "schedule_quiet"}, {"speedtest", "schedule_jitter_pct"}, {"speedtest", "automated_engine"},
		{"speedtest", "mixed_engines"}, {"speedtest", "librespeed_interval_min"}, {"speedtest", "cloudflare_interval_min"}}
}

// ConfigOfGeneral reads the general build's schedule from the settings. plannable are the
// engines the schedule could plan (automated_engine, or mixed_engines for all, within the
// build's engine set; iPerf3 left out when [iperf] automated_enabled is false or it has no
// server). The schedule is on or off by schedule_mode alone (owner decision Q1); refused as
// ConfigOf refuses it, with the general key list.
func ConfigOfGeneral(s speedconf.Settings, plannable []string) Config {
	c := Config{Interval: CycleOf(s.Speedtest, plannable), Quiet: s.Speedtest.ScheduleQuiet,
		JitterPct: int(min(max(s.Speedtest.ScheduleJitterPct, 0), maxJitterPct))}
	if is, bad := refusedByGeneral(s); bad {
		c.State, c.Issue, c.Line = StateRefused, is.Code, is.Line
		if is.Key != "" {
			c.Key = is.Section + "." + is.Key
		}
		return c
	}
	switch {
	case s.Speedtest.ScheduleMode != schema.SpeedtestScheduleModeScheduled:
		c.State = StateManual
	case len(plannable) == 0:
		c.State = StateNotConfigured
	default:
		c.State = StateWaiting
	}
	return c
}

// CycleOf is the general build's cycle (brief M-04c D3): the smallest interval among the
// plannable engines, an engine with 0 (or more than an hour) counting as an hour; an hour when
// none is plannable. The engines' own intervals then decide which of them a cycle runs.
func CycleOf(st speedconf.Speedtest, plannable []string) time.Duration {
	cycle := maxCycle
	for _, e := range plannable {
		m := general.IntervalMin(st, e)
		if m <= 0 || time.Duration(m)*time.Minute > maxCycle {
			continue
		}
		cycle = min(cycle, time.Duration(m)*time.Minute)
	}
	return cycle
}

// refusedByGeneral is refusedBy with the general key list: a refused schedule key first, then a
// continued value, then a dropped line.
func refusedByGeneral(s speedconf.Settings) (speedconf.Issue, bool) {
	for _, is := range s.Issues {
		if refusing(is.Code) && generalScheduleKey(is) {
			return is, true
		}
	}
	for _, is := range s.Issues {
		if is.Code == speedconf.CodeMultiline {
			return is, true
		}
	}
	if s.Lost != nil {
		return speedconf.Issue{Section: s.Lost.Section, Line: s.Lost.Line, Code: s.Lost.Code}, true
	}
	return speedconf.Issue{}, false
}

func generalScheduleKey(is speedconf.Issue) bool {
	for _, k := range generalScheduleKeys() {
		if is.Section == k[0] && is.Key == k[1] {
			return true
		}
	}
	return false
}
