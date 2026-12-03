//go:build !router

package sched

import (
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
)

// M04C B1, Q1: the general schedule's states; automated_enabled does not switch it off.
func TestConfigOfGeneralStates(t *testing.T) {
	s := on()
	s.Iperf.AutomatedEnabled = false
	for name, c := range map[string]struct {
		mode      schema.SpeedtestScheduleMode
		plannable []string
		want      string
	}{
		"waiting":        {schema.SpeedtestScheduleModeScheduled, []string{"librespeed"}, StateWaiting},
		"nothing to run": {schema.SpeedtestScheduleModeScheduled, nil, StateNotConfigured},
		"manual":         {schema.SpeedtestScheduleModeManual, []string{"librespeed"}, StateManual},
	} {
		s.Speedtest.ScheduleMode = c.mode
		if got := ConfigOfGeneral(s, c.plannable); got.State != c.want {
			t.Errorf("%s: %s", name, got.State)
		}
	}
}

// M04C R12: a refused engine key refuses the general schedule (not the router's).
func TestConfigOfGeneralRefusesEngineKeys(t *testing.T) {
	for _, key := range []string{"automated_engine", "mixed_engines", "librespeed_interval_min", "cloudflare_interval_min"} {
		s := on()
		s.Issues = []speedconf.Issue{{Section: "speedtest", Key: key, Code: "enum"}}
		if got := ConfigOfGeneral(s, []string{"iperf3"}); got.State != StateRefused || got.Key != "speedtest."+key {
			t.Errorf("%s: %+v", key, got)
		}
		if got := ConfigOf(s, 1); got.State == StateRefused {
			t.Errorf("%s refused the router's schedule", key)
		}
	}
}

// M04C D3: the cycle vectors.
func TestCycleVectors(t *testing.T) {
	for _, v := range []struct {
		ip, ls    int64
		plannable []string
		want      time.Duration
	}{
		{0, 0, []string{"iperf3", "librespeed"}, time.Hour},
		{30, 0, []string{"iperf3", "librespeed"}, 30 * time.Minute},
		{30, 0, []string{"librespeed"}, time.Hour},
		{90, 45, []string{"iperf3", "librespeed"}, 45 * time.Minute},
		{1, 0, []string{"iperf3"}, time.Minute},
		{0, 0, nil, time.Hour},
	} {
		var st speedconf.Speedtest
		st.Iperf3IntervalMin, st.LibreSpeed.IntervalMin = v.ip, v.ls
		if got := CycleOf(st, v.plannable); got != v.want {
			t.Errorf("%+v: %v", v, got)
		}
	}
}

// FuzzPlanCycle: any intervals and plannable set give a cycle in [1 min, 60 min].
func FuzzPlanCycle(f *testing.F) {
	f.Add(int64(0), int64(0), int64(0), uint8(7))
	f.Fuzz(func(t *testing.T, ip, ls, cf int64, mask uint8) {
		var st speedconf.Speedtest
		st.Iperf3IntervalMin, st.LibreSpeed.IntervalMin, st.CloudflareIntervalMin = ip, ls, cf
		var p []string
		for i, e := range []string{"iperf3", "librespeed", "cloudflare"} {
			if mask&(1<<i) != 0 {
				p = append(p, e)
			}
		}
		if c := CycleOf(st, p); c < time.Minute || c > time.Hour {
			t.Fatalf("cycle %v", c)
		}
	})
}
