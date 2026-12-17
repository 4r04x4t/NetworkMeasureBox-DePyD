//go:build !router

package general

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nmb/internal/botstat"
)

func TestTempWatchHysteresisAndRateLimit(t *testing.T) {
	var w tempWatch
	hot := botstat.Health{CPUTempKnown: true, CPUTempC: 83.4}
	warm := botstat.Health{CPUTempKnown: true, CPUTempC: 75.0}
	cool := botstat.Health{CPUTempKnown: true, CPUTempC: 68.5}

	if got := w.observe(botstat.Health{CPUTempKnown: false, CPUTempC: 99}, time.Minute); len(got) != 0 {
		t.Fatalf("unknown temp emitted: %+v", got)
	}
	if len(w.observe(hot, time.Minute)) != 0 || len(w.observe(hot, 2*time.Minute)) != 0 {
		t.Fatal("raised before 3 polls")
	}
	got := w.observe(hot, 3*time.Minute)
	if len(got) != 1 || got[0].key != "cpu_temp_high" || got[0].value != "83.4" || got[0].limit != "80" {
		t.Fatalf("raise %+v", got)
	}
	for i := range 5 {
		if n := w.observe(warm, time.Duration(4+i)*time.Minute); len(n) != 0 {
			t.Fatalf("cleared in hysteresis band: %+v", n)
		}
	}
	if len(w.observe(cool, 10*time.Minute)) != 0 || len(w.observe(cool, 11*time.Minute)) != 0 {
		t.Fatal("cleared before 3 cool polls")
	}
	got = w.observe(cool, 12*time.Minute)
	if len(got) != 1 || got[0].key != "cpu_temp_ok" || got[0].value != "68.5" {
		t.Fatalf("clear %+v", got)
	}
	// Third alert within one hour is rate-limited (max 2/hr).
	w.observe(hot, 15*time.Minute)
	w.observe(hot, 16*time.Minute)
	if got := w.observe(hot, 17*time.Minute); len(got) != 0 {
		t.Fatalf("expected rate limit hold, got %+v", got)
	}
}

func TestDiskWatchThresholds(t *testing.T) {
	var w diskWatch
	lowPct := botstat.Health{DiskKnown: true, DiskTotalMB: 10000, DiskFreeMB: 900, DiskFreePct: 9.0}
	mid := botstat.Health{DiskKnown: true, DiskTotalMB: 10000, DiskFreeMB: 1200, DiskFreePct: 12.0}
	ok := botstat.Health{DiskKnown: true, DiskTotalMB: 10000, DiskFreeMB: 2000, DiskFreePct: 20.0}

	w.observe(lowPct, time.Minute)
	w.observe(lowPct, 2*time.Minute)
	got := w.observe(lowPct, 3*time.Minute)
	if len(got) != 1 || got[0].key != "disk_low" || !strings.Contains(got[0].value, "900 MB") {
		t.Fatalf("low %+v", got)
	}
	for i := range 4 {
		if n := w.observe(mid, time.Duration(4+i)*time.Minute); len(n) != 0 {
			t.Fatalf("cleared too early: %+v", n)
		}
	}
	w.observe(ok, 10*time.Minute)
	w.observe(ok, 11*time.Minute)
	got = w.observe(ok, 12*time.Minute)
	if len(got) != 1 || got[0].key != "disk_ok" {
		t.Fatalf("ok %+v", got)
	}

	// MinFreeMB threshold triggers even if percentage > 10%.
	var wMin diskWatch
	minLow := botstat.Health{DiskKnown: true, DiskTotalMB: 10000, DiskFreeMB: 1500, DiskFreePct: 15.0, MinFreeMB: 2000}
	wMin.observe(minLow, time.Minute)
	wMin.observe(minLow, 2*time.Minute)
	gotMin := wMin.observe(minLow, 3*time.Minute)
	if len(gotMin) != 1 || gotMin[0].key != "disk_low" || gotMin[0].limit != "2000 MB" {
		t.Fatalf("min_free_mb alert %+v", gotMin)
	}
}

func TestDataCapWatchTransitions(t *testing.T) {
	var w dataCapWatch
	idleOK := []byte(`{"speed_sched_last":"ok","speed_last_status":"ok"}`)
	heldCap := []byte(`{"speed_sched_last":"held","speed_sched_last_reason":"data_budget_reached","speed_last_status":"not_run"}`)

	if got := w.observe(idleOK, time.Minute); len(got) != 0 {
		t.Fatalf("unexpected boot alert: %+v", got)
	}
	got := w.observe(heldCap, 2*time.Minute)
	if len(got) != 1 || got[0].key != "datacap_reached" || got[0].value != "data_budget_reached" {
		t.Fatalf("cap reached: %+v", got)
	}
	if rep := w.observe(heldCap, 3*time.Minute); len(rep) != 0 {
		t.Fatalf("duplicate cap alert: %+v", rep)
	}
	reset := w.observe(idleOK, 4*time.Minute)
	if len(reset) != 1 || reset[0].key != "datacap_reset" {
		t.Fatalf("cap reset: %+v", reset)
	}
}

func TestServiceWatchAllowListAndTransitions(t *testing.T) {
	var w serviceWatch
	s1 := botstat.Services{Known: true, Units: []botstat.Unit{
		{Unit: "nmb-netd.service", Loaded: true, Active: "failed"},
		{Unit: "unlisted.service", Loaded: true, Active: "failed"},
		{Unit: "nmb-bot.service", Loaded: false, Active: "failed"},
	}}
	got := w.observe(s1, time.Minute)
	if len(got) != 1 || got[0].key != "service_failed" || got[0].value != "nmb-netd.service" {
		t.Fatalf("service failed: %+v", got)
	}
	if rep := w.observe(s1, 2*time.Minute); len(rep) != 0 {
		t.Fatalf("duplicate failed: %+v", rep)
	}
	s2 := botstat.Services{Known: true, Units: []botstat.Unit{
		{Unit: "nmb-netd.service", Loaded: true, Active: "active"},
	}}
	got = w.observe(s2, 3*time.Minute)
	if len(got) != 1 || got[0].key != "service_recovered" || got[0].value != "nmb-netd.service" {
		t.Fatalf("service recovered: %+v", got)
	}
}

func TestHealthTextsAllLanguagesPresent(t *testing.T) {
	var all map[string]map[string]string
	if err := json.Unmarshal(qualityTexts, &all); err != nil {
		t.Fatal(err)
	}
	req := map[string][]string{
		"cpu_temp_high":     {"{name}", "{value}", "{limit}"},
		"cpu_temp_ok":       {"{name}", "{value}", "{limit}"},
		"disk_low":          {"{name}", "{value}", "{limit}"},
		"disk_ok":           {"{name}", "{value}", "{limit}"},
		"datacap_reached":   {"{name}", "{value}"},
		"datacap_reset":     {"{name}"},
		"service_failed":    {"{name}", "{value}"},
		"service_recovered": {"{name}", "{value}"},
	}
	for lang, tx := range all {
		checkHealthLangTexts(t, lang, tx, req)
	}
}

func checkHealthLangTexts(t *testing.T, lang string, tx map[string]string, req map[string][]string) {
	t.Helper()
	for key, placeholders := range req {
		if tx[key] == "" {
			t.Errorf("%s missing key %s", lang, key)
			continue
		}
		for _, ph := range placeholders {
			if strings.Count(tx[key], ph) != 1 {
				t.Errorf("%s %s missing placeholder %s", lang, key, ph)
			}
		}
	}
}
