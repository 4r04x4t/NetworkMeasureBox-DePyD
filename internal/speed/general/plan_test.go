package general

import (
	"reflect"
	"slices"
	"testing"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
)

const minute = int64(60_000)

// M17-R29: librespeed_interval_min counts from the run's cycle_ts with 30 s of slack; 0 is
// every run; an engine without a run is due.
func TestLibreSpeedInterval(t *testing.T) {
	st := speedconf.Speedtest{AutomatedEngine: "librespeed", MixedEngines: []string{"librespeed"}}
	st.LibreSpeed.IntervalMin = 60
	have := []string{"librespeed"}
	const cycle = int64(1_000_000_000)
	lastAt := func(ms int64) LastRun {
		return func(e string) (int64, bool) { return ms, e == "librespeed" }
	}
	cases := []struct {
		name string
		now  int64
		want []string
	}{
		{"59 min 29 s after: not due", cycle + 59*minute + 29_000, nil},
		{"59 min 30 s after: due (30 s slack)", cycle + 59*minute + 30_000, have},
		{"61 min after: due", cycle + 61*minute, have},
	}
	for _, c := range cases {
		if got := Plan(st, speed.TriggerScheduled, "", have, lastAt(cycle), c.now); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if got := Plan(st, speed.TriggerPerson, "", have, lastAt(cycle), cycle+minute); !reflect.DeepEqual(got, have) {
		t.Errorf("a person's run keeps no interval: %v", got)
	}
	if got := Plan(st, speed.TriggerScheduled, "", have, nil, cycle); !reflect.DeepEqual(got, have) {
		t.Errorf("no earlier run: %v", got)
	}
	st.LibreSpeed.IntervalMin = 0
	if got := Plan(st, speed.TriggerScheduled, "", have, lastAt(cycle), cycle+1); !reflect.DeepEqual(got, have) {
		t.Errorf("interval 0 is every run: %v", got)
	}
}

// M17-R29: the mixed run's order (iPerf3 last, LibreSpeed before it), mixed_engines filters only a
// scheduled run, and only the engines the build has are planned.
func TestMixedRunOrder(t *testing.T) {
	st := speedconf.Speedtest{AutomatedEngine: "all", MixedEngines: []string{"iperf3", "librespeed"}}
	have := []string{"iperf3", "librespeed", "cloudflare"}
	if got := Plan(st, speed.TriggerScheduled, "", have, nil, 0); !reflect.DeepEqual(got, []string{"librespeed", "iperf3"}) {
		t.Errorf("scheduled mixed %v", got)
	}
	if got := Plan(st, speed.TriggerPerson, "", have, nil, 0); !reflect.DeepEqual(got, []string{"cloudflare", "librespeed", "iperf3"}) {
		t.Errorf("person's mixed %v", got)
	}
	if got := Plan(st, speed.TriggerPerson, "ookla", have, nil, 0); len(got) != 0 {
		t.Errorf("an engine the build lacks: %v", got)
	}
	st.Iperf3IntervalMin = 120
	last := func(e string) (int64, bool) { return 0, e == "iperf3" }
	if got := Plan(st, speed.TriggerScheduled, "", have, last, 90*minute); !reflect.DeepEqual(got, []string{"librespeed"}) {
		t.Errorf("each engine its own interval: %v", got)
	}
}
