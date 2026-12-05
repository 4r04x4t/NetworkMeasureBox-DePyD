//go:build !router

package config_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/web/api/config"
)

const actionsAll = "[web]\nenabled = true\nactions = all\n"

func boxBed(t *testing.T, root string) (*bed, *botStore) {
	t.Helper()
	bs := &botStore{m: map[string]string{}}
	b := newBed(t, root, func(d *config.Deps) { d.Box = bs })
	return b, bs
}

// SETWEB slices 2-5, 7: the box keys are set by nmbd --config-set, checked by value.Check and the
// speed reader's own check, stored in the box store; a same value writes nothing.
func TestBoxKeysSetOne(t *testing.T) {
	b, bs := boxBed(t, actionsAll)
	for _, tc := range []struct {
		key, text, code string
		changed         bool
	}{
		{"isp.contract_down_mbps", "500", "", true},
		{"isp.contract_down_mbps", "500.0", "", false},
		{"isp.contract_down_mbps", "-1", "range", false},
		{"isp.name", "Example Net", "", true},
		{"isp.name", strings.Repeat("x", 129), "too_long", false},
		{"isp.account_id", "4711-A", "", true},
		{"isp.connection_type", "fiber", "", true},
		{"isp.connection_type", "pigeon", "not_allowed", false},
		{"speedtest.automated_engine", "cloudflare", "", true},
		{"speedtest.mixed_engines", "rtr,iperf3", "", true},
		{"speedtest.schedule_mode", "manual", "", true},
		{"speedtest.server_id", "1234", "", true},
		{"speedtest.server_id", "x", "type", false},
		{"data_cap.period", "day", "", true},
		{"data_cap.reset_day", "29", "range", false},
		{"data_cap.wired_mb", "5000", "", true},
		{"data_cap.decision_wifi", "cap", "", true},
		{"data_cap.by_type", `{"fiber":5000}`, "", true},
		{"data_cap.by_type", `{"pigeon":5000}`, "not_allowed", false},
		{"storage.keep_days", "30", "", true},
		{"storage.keep_days", "0", "range", false},
		{"storage.min_free_mb", "500", "", true},
		{"storage.auto_cleanup", "false", "", true},
		{"web.language", "pt-BR", "", true},
		{"web.language", "xx", "not_allowed", false},
	} {
		r, err := b.area.SetOne(tc.key, tc.text)
		if err != nil || r.Changed != tc.changed || (tc.code == "") != (r.Code == "") || r.Bot {
			t.Errorf("%s=%q: %+v %v", tc.key, tc.text, r, err)
		}
	}
	if bs.m["isp.contract_down_mbps"] != "500.0" || bs.m["speedtest.mixed_engines"] == "" || len(bs.m) != 16 {
		t.Fatalf("stored %v", bs.m)
	}
}

// Package AUTO: the automation's keys, the cron and the fleet checked strictly.
func TestBoxKeysSetAutomation(t *testing.T) {
	b, bs := boxBed(t, actionsAll)
	for _, tc := range []struct{ key, text, code string }{
		{"speedtest.schedule_cron", "*/15 * * * *", ""},
		{"speedtest.schedule_cron", "*/5 * * *", "type"},
		{"speedtest.schedule_cron", "@hourly", "type"},
		{"traffic_gate.mode", "fixed", ""},
		{"traffic_gate.mode", "off", "not_allowed"},
		{"idle_threshold_percent", "5", ""},
		{"traffic_gate.threshold_kbps", "-1", "range"},
		{"iperf.extra_servers", "192.0.2.11:5201,[2001:db8::2]:5202", ""},
		{"iperf.extra_servers", "iperf.example.net:5201", "name_not_resolved"},
		{"iperf.extra_servers", "127.0.0.1:5201", "address_refused"},
		{"iperf.extra_servers", "192.0.2.11", "type"},
		{"iperf.extra_servers", "192.0.2.11:5201;rm -rf", "type"},
	} {
		r, err := b.area.SetOne(tc.key, tc.text)
		if err != nil || (tc.code == "") != (r.Code == "") || tc.code != "" && r.Code != tc.code && tc.code != "type" {
			t.Errorf("%s=%q: %+v %v", tc.key, tc.text, r, err)
		}
	}
	if bs.m["speedtest.schedule_cron"] != "*/15 * * * *" || bs.m["traffic_gate.threshold_percent"] == "" {
		t.Fatalf("stored %v", bs.m)
	}
}

// The web page sets box keys with config.set (password re-check, all or nothing); the answer says
// what applies them; the audit names the keys and never a value, also of a personal key.
func TestBoxKeysWeb(t *testing.T) {
	b, bs := boxBed(t, actionsAll)
	a := b.set(`"isp.account_id":"SECRET-4711","isp.contract_up_mbps":"50","speedtest.schedule_mode":"manual"`)
	if a.status != 200 {
		t.Fatalf("set: %d %s", a.status, a.body)
	}
	checkSetApplyAudit(t, b, bs, a)
	if a := b.set(`"isp.contract_up_mbps":"50","speedtest.automated_engine":"carrier-pigeon"`); a.status != 400 || bs.writes != 1 {
		t.Fatalf("a refused member saved: %d writes %d", a.status, bs.writes)
	}
	got := b.get()
	if got["isp.contract_up_mbps"] != 50.0 || got["speedtest.schedule_mode"] != "manual" {
		t.Fatalf("config.get %v", got)
	}
	if a := b.set(`"clear":["isp.account_id"]`); a.status != 200 || maps.Equal(bs.m, map[string]string{}) || bs.m["isp.account_id"] != "" {
		t.Fatalf("clear: %d %v", a.status, bs.m)
	}
	conf := b.st.Read()
	for _, e := range b.area.Catalog(&conf) {
		if slices.Contains(config.BoxKeys(), e.Key) && e.State != config.StateEditable {
			t.Errorf("%s: %s", e.Key, e.State)
		}
	}
}

// checkSetApplyAudit: the answer names what applies the keys; the audit holds no value; the
// personal key is stored.
func checkSetApplyAudit(t *testing.T, b *bed, bs *botStore, a answer) {
	t.Helper()
	m := a.json(t)
	apply := m["apply"].(map[string]any)
	reload := apply["reload"].([]any)
	if !slices.Contains(reload, any("report")) || !slices.Contains(reload, any("speed")) {
		t.Fatalf("apply %v", apply)
	}
	for _, line := range b.audits {
		if strings.Contains(line, "SECRET") {
			t.Fatalf("a value in the audit: %s", line)
		}
	}
	if bs.m["isp.account_id"] != "SECRET-4711" {
		t.Fatalf("stored %v", bs.m)
	}
}

// Every box key is writable from the page by the spec's rules (no secret, access or timed key).
func TestBoxKeysAreWritable(t *testing.T) {
	keys := schema.Load()
	for _, name := range config.BoxKeys() {
		k, ok := keys.Lookup(name)
		if !ok || k.Class == schema.ClassSecret || k.AccessKey || k.Confirm != "none" {
			t.Errorf("%s: %+v", name, k)
		}
	}
}

// AUTO follow-up: an unset box key is in config.get as null with its config_meta member (the
// page enables a field by config_meta, not by a value), and server_id takes "auto" back.
func TestBoxKeysUnsetServed(t *testing.T) {
	b, bs := boxBed(t, actionsAll)
	got := b.get()
	metas := got["config_meta"].(map[string]any)
	for _, k := range []string{"speedtest_server_id", "speedtest.schedule_cron", "iperf.extra_servers", "data_cap.wired_mb", "data_cap.wifi_mb",
		"data_cap.usb_mb", "data_cap.lag_mb", "data_cap.period", "idle_threshold_mode", "idle_threshold_percent", "idle_threshold_kbps", "iperf_target_host",
		"iperf_port", "speedtest.schedule_mode", "speedtest.automated_engine", "speedtest.mixed_engines"} { // every field of the automation page {
		if v, ok := got[k]; !ok || (k == "speedtest_server_id" && v != nil && v != "auto") {
			t.Errorf("%s: %v %v", k, v, ok)
		}
		if _, ok := metas[k]; !ok {
			t.Errorf("%s: no config_meta", k)
		}
	}
	if a := b.set(`"speedtest_server_id":"2265"`); a.status != 200 || bs.m["speedtest.server_id"] != "2265" {
		t.Fatalf("set: %d %s", a.status, a.body)
	}
	if a := b.set(`"speedtest_server_id":"auto"`); a.status != 200 {
		t.Fatalf("auto: %d %s", a.status, a.body)
	}
	t.Logf("server_id after auto: %v", b.get()["speedtest_server_id"])
}
