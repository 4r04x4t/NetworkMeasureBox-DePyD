package budget

import (
	"math"
	"path/filepath"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speedstore"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func settings(t *testing.T, edit func(*speedconf.DataCap, *speedconf.Speedtest)) speedconf.Settings {
	t.Helper()
	s := speedconf.Read(speedconf.Source{Folder: filepath.Join(t.TempDir(), "none")})
	if edit != nil {
		edit(&s.DataCap, &s.Speedtest)
	}
	return s
}

func used(link string, period, day int64) speedstore.Usage {
	return speedstore.Usage{DayBytes: day, PeriodBytes: period, Links: []speedstore.LinkUsage{{Link: link, PeriodBytes: period, DayBytes: day}}}
}

func n(v int64) schema.OptInt { return schema.OptInt{Value: v, Set: true} }

// M04A-R9, R10 (M-05 3.3.2, 3.4.2, 3.4.6): the admission table.
//
//nmb:allow-long one line per admission case
func TestAdmit(t *testing.T) {
	const ov = 2 << 20
	for _, tc := range []struct {
		name    string
		class   Class
		origin  Origin
		edit    func(*speedconf.DataCap, *speedconf.Speedtest)
		usage   speedstore.Usage
		usageOK bool
		reason  speed.Reason
		max     uint64 // 0: unlimited when admitted
	}{
		{"no cap: unlimited", ClassWired, OriginScheduled, nil, speedstore.Usage{}, true, "", 0},
		{"no cap, usage unreadable: unlimited", ClassWired, OriginScheduled, nil, speedstore.Usage{}, false, "", 0},
		{"usb undecided", ClassUSB, OriginScheduled, nil, speedstore.Usage{}, true, ReasonMeteredUndecided, 0},
		{"usb undecided holds a person", ClassUSB, OriginPerson, nil, speedstore.Usage{}, true, ReasonMeteredUndecided, 0},
		{"usb cap without number: undecided", ClassUSB, OriginScheduled, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.DecisionUSB = "cap" }, speedstore.Usage{}, true, ReasonMeteredUndecided, 0},
		{"usb unlimited", ClassUSB, OriginScheduled, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.DecisionUSB = "unlimited"; d.USBMB = n(1) }, used("usb0", 9e6, 0), true, "", 0},
		{"wired number without decision: not applied", ClassWired, OriginScheduled, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.WiredMB = n(1) }, used("wan0", 9e6, 0), true, "", 0},
		{"wired cap reached at equal", ClassWired, OriginScheduled, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.DecisionWired = "cap"; d.WiredMB = n(5) }, used("wan0", 5e6, 0), true, ReasonCapReached, 0},
		{"wired cap, a person runs unlimited", ClassWired, OriginPerson, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.DecisionWired = "cap"; d.WiredMB = n(5) }, used("wan0", 9e6, 0), true, "", 0},
		// RTWEB2 Q3: a run from the web page is held to every cap, like a scheduled one
		{"wired cap holds a web run", ClassWired, OriginWeb, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.DecisionWired = "cap"; d.WiredMB = n(5) }, used("wan0", 9e6, 0), true, ReasonCapReached, 0},
		{"daily limit holds a web run", ClassWired, OriginWeb, func(_ *speedconf.DataCap, s *speedconf.Speedtest) { s.DailyDataLimitMB = 1.5 }, used("wan0", 0, 1_500_000), true, ReasonDailyLimit, 0},
		{"no cap: a web run is unlimited", ClassWired, OriginWeb, nil, speedstore.Usage{}, true, "", 0},
		{"wired cap left", ClassWired, OriginScheduled, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.DecisionWired = "cap"; d.WiredMB = n(100) }, used("wan0", 10e6, 0), true, "", 90e6 - ov},
		{"another link's usage does not count", ClassWired, OriginScheduled, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.DecisionWired = "cap"; d.WiredMB = n(100) }, used("wlan0", 99e6, 0), true, "", 100e6 - ov},
		{"cap, usage unreadable: fail closed", ClassWired, OriginScheduled, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.DecisionWired = "cap"; d.WiredMB = n(100) }, speedstore.Usage{}, false, ReasonCountFailed, 0},
		{"daily limit reached", ClassWifi, OriginScheduled, func(_ *speedconf.DataCap, s *speedconf.Speedtest) { s.DailyDataLimitMB = 1.5 }, used("wlan0", 0, 1_500_000), true, ReasonDailyLimit, 0},
		{"daily limit is the smaller", ClassWired, OriginScheduled, func(d *speedconf.DataCap, s *speedconf.Speedtest) {
			d.DecisionWired = "cap"
			d.WiredMB = n(100)
			s.DailyDataLimitMB = 20
		}, used("wan0", 10e6, 10e6), true, "", 10e6 - ov},
		{"remaining below the overshoot", ClassWired, OriginScheduled, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.DecisionWired = "cap"; d.WiredMB = n(3) }, used("wan0", 1e6, 0), true, speed.ReasonDataBudget, 0},
		{"remaining below minimum viable budget", ClassWired, OriginScheduled, func(d *speedconf.DataCap, _ *speedconf.Speedtest) { d.DecisionWired = "cap"; d.WiredMB = n(3) }, used("wan0", 3_000_000-ov-220, 0), true, speed.ReasonDataBudget, 0},
		{"usb type cap fwa", ClassUSB, OriginScheduled, func(d *speedconf.DataCap, _ *speedconf.Speedtest) {
			d.DecisionUSB = "cap"
			d.USBMB = n(100)
			d.ByType = map[string]int64{"fwa": 4}
		}, used("usb0", 4e6, 0), true, ReasonCapReached, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			link := "wan0"
			switch tc.class {
			case ClassUSB:
				link = "usb0"
			case ClassWifi:
				link = "wlan0"
			}
			trust := speedstore.UsageTrust{PeriodKnown: tc.usageOK, DayKnown: tc.usageOK}
			v := Admit(Input{Origin: tc.origin, Link: link, Facts: Facts{Class: tc.class}, Settings: settings(t, tc.edit), Usage: tc.usage, Trust: trust, Overshoot: ov})
			if v.Reason != tc.reason {
				t.Fatalf("reason %q, want %q (%+v)", v.Reason, tc.reason, v)
			}
			if tc.reason != "" {
				return
			}
			want := tc.max / 11 * 10 // the header factor (round 2, M1)
			if !v.Budget.Decided || v.Budget.Unlimited != (tc.max == 0) || v.Budget.MaxBytes != want {
				t.Errorf("budget %+v, want max %d", v.Budget, want)
			}
		})
	}
}

// M04A-R8 (M-05 3.2.2): the larger figure counts; a reset starts a new delta; a failed read is
// never 0; fewer than two good samples is no delta.
func TestCountAndSampler(t *testing.T) {
	var s Sampler
	s.Add(1000, true)
	s.Add(0, false)
	s.Add(1500, true)
	s.Add(200, true) // reset
	s.Add(700, true)
	if c := s.Counter(); !c.Known || c.Bytes != 1000 || s.Resets() != 1 {
		t.Errorf("counter %+v resets %d", c, s.Resets())
	}
	var one Sampler
	one.Add(5, true)
	if one.Counter().Known {
		t.Error("one sample is a delta")
	}
	if Count(900, Counter{Bytes: 1000, Known: true}) != 1000 || Count(900, Counter{Bytes: 5000}) != 900 || Count(900, Counter{Bytes: 10, Known: true}) != 900 {
		t.Error("Count")
	}
	if mbBytes(math.MaxInt64) != math.MaxInt64 {
		t.Error("mbBytes overflow")
	}
}
