//go:build !router

package config_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/config/settingsdoc"
	"nmb/internal/config/speedconf"
	"nmb/internal/web/api/config"
)

// catalogConf sets keys of each kind in root's file: a web key, a read-only key, an invalid
// read-only value, a secret the build does not read and the trusted interfaces with spaces.
const catalogConf = rootConf + "[data_cap]\nperiod = month\nreset_day = 99\n[telegram]\ntoken = 123456:ABCdefGhIJKlmnoPQRstuVWXyz0123456789\n" +
	"[web]\ntrusted_interfaces = eth0 wlan0\n[smtp]\npassword = hunter2hunter2\n"

func keysOf(t *testing.T, b *bed) (map[string]map[string]any, string) {
	t.Helper()
	a := b.do("GET", "/api/config/keys", "")
	if a.status != 200 {
		t.Fatalf("config.keys: %d %s", a.status, a.body)
	}
	var body struct {
		Keys        []map[string]any `json:"keys"`
		WebSettings string           `json:"web_settings"`
	}
	if err := json.Unmarshal(a.body, &body); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, k := range body.Keys {
		out[k["key"].(string)] = k
	}
	return out, string(a.body)
}

// Every active key is listed once, with a description, in exactly one state; the editable ones
// are the web table's eight; the read-only ones are those the general build reads.
func TestSettingsAll_EveryActiveKeyListed(t *testing.T) {
	b := newBed(t, catalogConf)
	keys, _ := keysOf(t, b)
	count := map[string]int{}
	for _, k := range schema.Load().Keys() {
		e, listed := keys[k.Name]
		if (k.Status == schema.StatusActive) != listed {
			t.Errorf("%s: listed %v, status %s", k.Name, listed, k.Status)
			continue
		}
		if !listed {
			continue
		}
		if _, ok := settingsdoc.Key(k.Name); !ok {
			t.Errorf("%s: no description", k.Name)
		}
		count[e["state"].(string)]++
		if e["state"] == config.StateNotInBuild && (e["value"] != nil || e["source"] != nil) {
			t.Errorf("%s: a value outside the build: %v", k.Name, e)
		}
	}
	readOnly := 0
	for _, name := range speedconf.GeneralReadKeys() {
		if k, ok := schema.Load().Lookup(name); ok && k.Status == schema.StatusActive {
			readOnly++
		}
	}
	if count[config.StateEditable] != 8 || count[config.StateReadOnly] != readOnly-8 {
		t.Fatalf("states %v", count)
	}
	t.Logf("states %v", count)
}

// Values: root's valid value (file), an invalid one (default, source invalid), the trusted list
// read as the server reads it, a web key with its API name.
func TestSettingsAll_Values(t *testing.T) {
	b := newBed(t, catalogConf)
	keys, _ := keysOf(t, b)
	for name, want := range map[string][2]string{
		"data_cap.period":        {"month", "file"},
		"data_cap.reset_day":     {"1", "invalid"},
		"web.trusted_interfaces": {"eth0, wlan0", "file"},
		"iperf.duration":         {"12", "file"},
	} {
		e := keys[name]
		if v, _ := e["value"].(string); v != want[0] || e["source"] != want[1] {
			t.Errorf("%s: %v %v, want %v", name, e["value"], e["source"], want)
		}
	}
	if e := keys["iperf.auto_direction"]; e["api"] != "iperf_direction" || e["state"] != config.StateEditable {
		t.Errorf("auto_direction: %v", e)
	}
	if e := keys["web.trusted_interfaces"]; e["state"] != config.StateReadOnly {
		t.Errorf("trusted_interfaces is not read only: %v", e)
	}
}

// Secrets: no value, no default; only whether root's file sets one; the text never appears.
func TestSettingsAll_SecretsMasked(t *testing.T) {
	b := newBed(t, catalogConf)
	keys, raw := keysOf(t, b)
	if strings.Contains(raw, "hunter2") || strings.Contains(raw, "ABCdef") {
		t.Fatal("a secret's text in config.keys")
	}
	for name, e := range keys {
		if e["class"] == "secret" {
			if _, has := e["value"]; has {
				t.Errorf("%s: value sent", name)
			}
			if _, has := e["default"]; has {
				t.Errorf("%s: default sent", name)
			}
		}
	}
}

// config.keys needs the owner's session like config.get.
func TestSettingsAll_KeysNeedLogin(t *testing.T) {
	b := newBed(t, catalogConf)
	b.cookie = ""
	if a := b.do("GET", "/api/config/keys", ""); a.status != 401 && a.status != 403 {
		t.Fatalf("without login: %d", a.status)
	}
}

// SetOne (the CLI's set): the web table's check, the same file; a key outside the table refused;
// a bad value refused with the code and nothing written; never a value in the result.
func TestSettingsAll_SetOne(t *testing.T) {
	b := newBed(t, catalogConf)
	r, err := b.area.SetOne("iperf.target_port", "5300")
	if err != nil || !r.Changed || !strings.Contains(b.st.file(), "target_port = 5300") {
		t.Fatalf("set: %+v %v %q", r, err, b.st.file())
	}
	if r, err = b.area.SetOne("iperf_port", "5300"); err != nil || r.Changed {
		t.Fatalf("same value: %+v %v", r, err)
	}
	writes := b.st.writes
	for _, c := range []struct{ name, val, code string }{
		{"iperf.target_port", "70000", "range"}, {"iperf_parallel", "x", ""}, {"iperf.auto_direction", "sideways", ""},
	} {
		r, err := b.area.SetOne(c.name, c.val)
		if err != nil || r.Code == "" || (c.code != "" && r.Code != c.code) {
			t.Errorf("%+v: %+v %v", c, r, err)
		}
	}
	for _, name := range []string{"web.trusted_interfaces", "telegram.token", "data_cap.period", "web.admin_password_hash"} {
		if _, err := b.area.SetOne(name, "x"); !errors.Is(err, config.ErrNotEditable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := b.area.SetOne("no.such", "x"); !errors.Is(err, config.ErrUnknownKey) {
		t.Errorf("unknown: %v", err)
	}
	if b.st.writes != writes {
		t.Fatal("a refused set wrote the file")
	}
}

// SetOne obeys root's switch: with [web] actions = off nothing is written.
func TestSettingsAll_SetOneOff(t *testing.T) {
	b := newBed(t, "[web]\nenabled = true\nactions = off\n")
	if _, err := b.area.SetOne("iperf.target_port", "5300"); !errors.Is(err, config.ErrOff) || b.st.writes != 0 {
		t.Fatalf("off: %v %d", err, b.st.writes)
	}
}
