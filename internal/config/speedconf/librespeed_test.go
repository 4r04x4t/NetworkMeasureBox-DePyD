package speedconf

import (
	"reflect"
	"strings"
	"testing"

	"nmb/internal/config/schema"
)

// defaultSpeedtest is [speedtest] of a read without a file.
func defaultSpeedtest() Speedtest {
	return Speedtest{Iperf3IntervalMin: 60, OoklaIntervalMin: 60, ScheduleMode: schema.SpeedtestScheduleModeScheduled,
		ScheduleJitterPct: 10, AutomatedEngine: schema.SpeedtestAutomatedEngineAll,
		MixedEngines: []string{"cloudflare", "rtr", "iperf3", "librespeed"}, // Ookla by hand only (owner, 2026-12-03)
		LibreSpeed:   LibreSpeed{Streams: 4, Duration: 10, AllowHTTP: true, ListURL: listURLDefault()}}
}

// listURLDefault is the row's default (the public list; a reviewed text default, T-21).
func listURLDefault() string {
	k, _ := newKeyTable().Lookup("speedtest.librespeed_list_url")
	return k.Default
}

// M17-R28: the librespeed_* keys of brief M-17 section 6 with their bounds, and librespeed as a
// word of automated_engine and mixed_engines.
func TestSpeedconfLibreSpeedKeys(t *testing.T) {
	long := "https://speed.example/" + strings.Repeat("a", 491) // 513 bytes: one over the item bound
	s := Read(confDir(t, `[speedtest]
automated_engine = LibreSpeed
mixed_engines = librespeed, iperf3, nosuch, librespeed
librespeed_interval_min = 120
librespeed_server = speed.example
librespeed_servers = https://a.speed.example/backend, http://192.0.2.7:8080/, ftp://x.speed.example/, `+long+`
librespeed_streams = 8
librespeed_duration = 15
librespeed_allow_http = no
librespeed_list_url =
librespeed_getip = yes
`))
	want := LibreSpeed{IntervalMin: 120, Server: "speed.example", Streams: 8, Duration: 15, GetIP: true,
		Servers: []string{"https://a.speed.example/backend", "http://192.0.2.7:8080/"}}
	if !reflect.DeepEqual(s.Speedtest.LibreSpeed, want) {
		t.Errorf("librespeed %+v, want %+v", s.Speedtest.LibreSpeed, want)
	}
	if s.Speedtest.AutomatedEngine != "librespeed" {
		t.Errorf("automated_engine %q", s.Speedtest.AutomatedEngine)
	}
	if !reflect.DeepEqual(s.Speedtest.MixedEngines, []string{"librespeed", "iperf3"}) {
		t.Errorf("mixed_engines %v", s.Speedtest.MixedEngines)
	}
	if n := countCode(s.Issues, CodeItemDropped); n != 2 {
		t.Errorf("item_dropped issues %d (%v), want 2 (mixed_engines, librespeed_servers)", n, s.Issues)
	}
}

// M17-R28: a value out of its row's bounds keeps the default and is reported.
func TestSpeedconfLibreSpeedBounds(t *testing.T) {
	cases := []string{"librespeed_streams = 0", "librespeed_streams = 9", "librespeed_duration = 4",
		"librespeed_duration = 16", "librespeed_interval_min = 10081", "librespeed_list_url = http://speed.example/s",
		"librespeed_server = " + strings.Repeat("a", 256), "librespeed_list_url = https://u:p@speed.example/"}
	for _, line := range cases {
		s := Read(confDir(t, "[speedtest]\n"+line+"\n"))
		if !reflect.DeepEqual(s.Speedtest.LibreSpeed, defaultSpeedtest().LibreSpeed) || len(s.Issues) != 1 {
			t.Errorf("%s: %+v issues %v", line, s.Speedtest.LibreSpeed, s.Issues)
		}
	}
}

func countCode(issues []Issue, code string) int {
	n := 0
	for _, i := range issues {
		if i.Code == code {
			n++
		}
	}
	return n
}

// SCHEDFIX2: a list written with spaces or semicolons (as on the boxes: "iperf3 librespeed")
// reads as its items, with no issue.
func TestSpeedconfListSeparators(t *testing.T) {
	for _, in := range []string{"iperf3 librespeed", "iperf3;librespeed", "iperf3 ; librespeed", " iperf3  librespeed "} {
		s := Read(confDir(t, "[speedtest]\nmixed_engines = "+in+"\n"))
		if !reflect.DeepEqual(s.Speedtest.MixedEngines, []string{"iperf3", "librespeed"}) {
			t.Errorf("%q: mixed_engines %v", in, s.Speedtest.MixedEngines)
		}
		if len(s.Issues) != 0 {
			t.Errorf("%q: issues %v", in, s.Issues)
		}
	}
}
