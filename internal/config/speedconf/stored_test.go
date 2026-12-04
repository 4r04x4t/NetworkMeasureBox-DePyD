//go:build !router

package speedconf

import (
	"testing"

	"nmb/internal/config/schema"
)

// SETWEB: a stored value goes through the reader's own field check; a refused one changes
// nothing; a key the reader does not type is not applied.
func TestApplyStored(t *testing.T) {
	var s Settings
	s.DataCap.ResetDay = 1
	ApplyStored(&s, map[string]string{"data_cap.reset_day": "40", "data_cap.period": "day", "speedtest.automated_engine": "rtr",
		"isp.name": "x", "speedtest.mixed_engines": "rtr,rtr"})
	if s.DataCap.ResetDay != 1 || s.DataCap.Period != schema.DataCapPeriod("day") || s.Speedtest.AutomatedEngine != "rtr" || len(s.Speedtest.MixedEngines) != 1 {
		t.Fatalf("%+v %+v", s.DataCap, s.Speedtest)
	}
	for name, want := range map[string]string{"data_cap.reset_day 40": "range", "isp.name x": CodeUnknownField, "data_cap.period day": "", "speedtest.mixed_engines rtr,rtr": CodeItemDropped,
		"data_cap.by_type {\"fiber\":5000}": ""} {
		var key, text string
		for i := range name {
			if name[i] == ' ' {
				key, text = name[:i], name[i+1:]
				break
			}
		}
		if got := CheckStored(key, text); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if CheckStored("data_cap.period", "day\nx") == "" {
		t.Fatal("a line break passed")
	}
}
