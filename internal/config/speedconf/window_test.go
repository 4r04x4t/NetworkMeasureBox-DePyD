package speedconf

import (
	"fmt"
	"testing"
)

// M04B-R1, R9: the window's one form; everything else is refused with a code, nothing guessed.
func TestParseWindow(t *testing.T) {
	good := map[string]Window{
		"":            {},
		"00:00-23:59": {Set: true, Start: 0, End: 1439},
		"23:30-06:15": {Set: true, Start: 1410, End: 375},
		"01:00-01:01": {Set: true, Start: 60, End: 61},
	}
	for in, want := range good {
		if got, err := ParseWindow(in); err != nil || got != want {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	bad := map[string]string{
		"1:00-2:00": "type", "01:00-02:0": "type", "01:00 - 02:00": "type", "01:00–02:00": "type", "01.00-02.00": "type",
		"01:00-02:00 ": "type", " 01:00-02:00": "type", "0١:00-02:00": "type", "01:00/02:00": "type", "aa:00-02:00": "type",
		"+1:00-02:00": "type", "24:00-02:00": "range", "01:60-02:00": "range", "01:00-24:00": "range", "01:00-01:00": "range",
		"-": "type", "22-06": "type", "always": "type",
	}
	for in, code := range bad {
		if w, err := ParseWindow(in); err == nil || codeOf(err) != code || w != (Window{}) {
			t.Errorf("%q: %+v %v, want the code %s", in, w, err, code)
		}
	}
}

// M04B-R9: [start, end), also across midnight; no window holds nothing.
func TestWindowHolds(t *testing.T) {
	day := Window{Set: true, Start: 60, End: 120}
	night := Window{Set: true, Start: 1380, End: 360}
	for _, c := range []struct {
		w      Window
		minute int
		want   bool
	}{
		{day, 59, false}, {day, 60, true}, {day, 119, true}, {day, 120, false},
		{night, 1379, false}, {night, 1380, true}, {night, 1439, true}, {night, 0, true}, {night, 359, true}, {night, 360, false},
		{night, 720, false}, {Window{}, 0, false}, {Window{Start: 0, End: 1439}, 5, false}, {day, -1, false}, {night, 1440, false},
	} {
		if got := c.w.Holds(c.minute); got != c.want {
			t.Errorf("%+v at %d: %v", c.w, c.minute, got)
		}
	}
}

// M04B-R1: the schedule's keys in the file: a bad value is an issue on its key with its code and
// the key keeps its default (the schedule then refuses to run: internal/speed/sched).
func TestScheduleKeys(t *testing.T) {
	for _, c := range []struct{ line, key, code string }{
		{"schedule_quiet = 22-06", "schedule_quiet", "type"},
		{"schedule_quiet = 25:00-06:00", "schedule_quiet", "range"},
		{"schedule_quiet = 22:00-06:00 daily", "schedule_quiet", "too_long"},
		{"schedule_jitter_pct = 51", "schedule_jitter_pct", "range"},
		{"schedule_jitter_pct = -1", "schedule_jitter_pct", "range"},
		{"schedule_jitter_pct = ten", "schedule_jitter_pct", "type"},
		{"schedule_mode = sometimes", "schedule_mode", "enum"},
		{"iperf3_interval_min = 10081", "iperf3_interval_min", "range"},
		{"iperf3_interval_min = 1h", "iperf3_interval_min", "type"},
	} {
		s := Read(confDir(t, "[speedtest]\n"+c.line+"\n"))
		if len(s.Issues) != 1 || s.Issues[0].Key != c.key || s.Issues[0].Code != c.code || s.Issues[0].Section != "speedtest" {
			t.Errorf("%s: issues %+v", c.line, s.Issues)
		}
		if s.Speedtest.ScheduleQuiet.Set || s.Speedtest.ScheduleJitterPct != 10 || s.Speedtest.Iperf3IntervalMin != 60 {
			t.Errorf("%s: a refused value was taken: %+v", c.line, s.Speedtest)
		}
	}
	s := Read(confDir(t, "[iperf]\nautomated_enabled = maybe\n"))
	if len(s.Issues) != 1 || s.Issues[0].Key != "automated_enabled" || s.Iperf.AutomatedEnabled {
		t.Errorf("automated_enabled: %+v %v", s.Issues, s.Iperf.AutomatedEnabled)
	}
	if s := Read(confDir(t, "[speedtest]\nschedule_quiet =\nschedule_jitter_pct = 0\n")); len(s.Issues) != 0 || s.Speedtest.ScheduleQuiet.Set || s.Speedtest.ScheduleJitterPct != 0 {
		t.Errorf("empty window, no jitter: %+v %+v", s.Issues, s.Speedtest)
	}
}

func FuzzParseWindow(f *testing.F) {
	for _, s := range []string{"", "22:00-06:00", "00:00-00:00", "24:00-25:61", "aa:bb-cc:dd", "22:00-06:0"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		w, err := ParseWindow(s)
		if err != nil {
			if w != (Window{}) {
				t.Fatalf("%q: refused but %+v", s, w)
			}
			return
		}
		if s == "" {
			if w.Set {
				t.Fatal("the empty text is a window")
			}
			return
		}
		if back := fmt.Sprintf("%02d:%02d-%02d:%02d", w.Start/60, w.Start%60, w.End/60, w.End%60); back != s || !w.Set || w.Start == w.End {
			t.Fatalf("%q read as %+v (%s)", s, w, back)
		}
	})
}
