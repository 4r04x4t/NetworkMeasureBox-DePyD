//go:build !router

package config_test

import (
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/web/server"
)

// The member names of the build's web keys: keys.json's api_name (none is pending since the
// SETTINGS-ALL package named the last three: pendingAPIName is empty).
var (
	servedNames    = []string{"iperf_target_host", "iperf_port", "iperf_duration", "iperf_parallel", "iperf_direction", "iperf_automated_enabled", "iperf3_interval_min", "daily_data_limit_mb"}
	pendingAPIName = []string{}
)

// REQ-TS-0124: a saved setting is read back with its new value and source web.
func TestS02d_SetThenGetSourceWeb(t *testing.T) {
	b := newBed(t, rootConf)
	m := b.get()
	if m["iperf_port"] != 5201.0 || meta(t, m, "iperf_port")["source"] != "default" {
		t.Fatalf("before: %v %v", m["iperf_port"], meta(t, m, "iperf_port"))
	}
	a := b.set(`"iperf_port":5202`)
	if a.status != 200 {
		t.Fatalf("set: %d %s", a.status, a.body)
	}
	body := a.json(t)
	if keys, _ := body["saved_keys"].([]any); len(keys) != 1 || keys[0] != "iperf_port" {
		t.Fatalf("saved_keys: %s", a.body)
	}
	if !strings.Contains(string(a.body), `"apply":{"reload":["speed"],"restart":[]}`) || !strings.Contains(string(a.body), `"warnings":[]`) {
		t.Fatalf("answer: %s", a.body)
	}
	m = b.get()
	if m["iperf_port"] != 5202.0 || meta(t, m, "iperf_port")["source"] != "web" {
		t.Fatalf("after: %v %v", m["iperf_port"], meta(t, m, "iperf_port"))
	}
	if b.st.file() != "[iperf]\ntarget_port = 5202\n" {
		t.Fatalf("override file %q", b.st.file())
	}
	if len(b.audits) != 1 || b.audits[0] != "web_settings_changed:iperf_port" {
		t.Fatalf("audit %v", b.audits)
	}
}

// S02-R16: config.get answers the web keys by API name, typed, with source, lock and range.
func TestS02d_ConfigGetSpeedKeys(t *testing.T) {
	b := newBed(t, rootConf)
	m := b.get()
	var got []string
	for k := range m {
		if k != "config_meta" && k != "web_settings" {
			got = append(got, k)
		}
	}
	sort.Strings(got)
	want := slices.Clone(servedNames)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("members %v, want %v", got, want)
	}
	if m["iperf_target_host"] != nil || m["iperf_duration"] != 12.0 || m["iperf_automated_enabled"] != false ||
		m["iperf_direction"] != "both" || m["web_settings"] != "none" {
		t.Fatalf("values: %v", m)
	}
	checkSpeedKeyMeta(t, m)
}

// checkSpeedKeyMeta: source, lock, range and allowed values of the iperf keys.
func checkSpeedKeyMeta(t *testing.T, m map[string]any) {
	t.Helper()
	d := meta(t, m, "iperf_duration")
	if d["source"] != "file" || d["locked"] != false || d["min"] != 3.0 || d["max"] != 60.0 {
		t.Fatalf("duration meta %v", d)
	}
	if dir := meta(t, m, "iperf_direction"); !slices.Equal(anyStrings(dir["allowed"]), []string{"both", "download", "upload"}) {
		t.Fatalf("direction meta %v", dir)
	}
	if h := meta(t, m, "iperf_target_host"); h["min"] != nil || h["max"] != nil || h["source"] != "default" {
		t.Fatalf("host meta %v", h)
	}
}

func anyStrings(v any) []string {
	var out []string
	l, _ := v.([]any)
	for _, x := range l {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

// Brief 5.4: the names come from spec/config/keys.json, not from a hand-written list; a web key
// without an api_name is served under its F-04a name, and only the three listed in
// pendingAPIName are (none now; when keys.json names them, this test fails until the list is emptied).
func TestS02d_NamesFromKeysJSON(t *testing.T) {
	raw, err := os.ReadFile("../../../../spec/config/keys.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Keys map[string]struct {
			APIName string `json:"api_name"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	b := newBed(t, rootConf)
	var fallback []string
	for name := range b.get()["config_meta"].(map[string]any) {
		if k, ok := spec.Keys[name]; ok && k.APIName == "" {
			fallback = append(fallback, name)
			continue
		}
		found := false
		for _, k := range spec.Keys {
			found = found || k.APIName == name
		}
		if !found {
			t.Errorf("member %s is neither an api_name nor a key of keys.json", name)
		}
	}
	sort.Strings(fallback)
	want := slices.Clone(pendingAPIName)
	sort.Strings(want)
	if !slices.Equal(fallback, want) {
		t.Fatalf("keys served under their F-04a name %v, want %v", fallback, want)
	}
}

// S02-R17, T-IN-3: one member sent changes exactly that key; earlier web values stay; the
// __KEEP_CURRENT__ mark keeps a key (F-04a 3.6) and a value equal to the effective one is no
// change; members not sent are not changed.
func TestS02d_OneMemberOneKey(t *testing.T) {
	b := newBed(t, rootConf)
	if a := b.set(`"iperf_parallel":"2"`); a.status != 200 {
		t.Fatalf("set: %d %s", a.status, a.body)
	}
	if b.st.file() != "[iperf]\nparallel = 2\n" {
		t.Fatalf("file %q", b.st.file())
	}
	a := b.set(`"iperf_parallel":"__KEEP_CURRENT__","iperf_target_port":6000,"iperf_duration":12,"iperf_automated_enabled":"  __KEEP_CURRENT__ "`)
	if a.status != 200 || !strings.Contains(string(a.body), `"saved_keys":["iperf_port"]`) {
		t.Fatalf("keep-current: %d %s", a.status, a.body)
	}
	if b.st.file() != "[iperf]\ntarget_port = 6000\nparallel = 2\n" {
		t.Fatalf("file %q", b.st.file())
	}
	m := b.get()
	if meta(t, m, "iperf_duration")["source"] != "file" || m["iperf_parallel"] != 2.0 {
		t.Fatalf("after: %v", m)
	}
	writes := b.st.writes
	if a := b.set(`"iperf_port":6000`); a.status != 200 || !strings.Contains(string(a.body), `"saved_keys":[]`) ||
		!strings.Contains(string(a.body), `"reload":[]`) || b.st.writes != writes {
		t.Fatalf("no change: %d %s writes %d", a.status, a.body, b.st.writes-writes)
	}
}

// S02-R17, KF-0242, KF-0245: every member is checked before anything is written; one bad member
// refuses all, every issue is listed, and the password is not even checked.
func TestS02d_AllOrNothing(t *testing.T) {
	b := newBed(t, rootConf)
	a := b.set(`"iperf_parallel":2,"iperf_port":70000,"iperf_target_host":"example.com","daily_data_limit_mb":-1`)
	if a.status != 400 || a.code(t) != "invalid" {
		t.Fatalf("status %d %s", a.status, a.body)
	}
	issues, _ := a.errorOf(t)["issues"].([]any)
	got := map[string]string{}
	for _, x := range issues {
		is := x.(map[string]any)
		got[is["field"].(string)] = is["code"].(string)
		if !strings.HasPrefix(is["key"].(string), "config.error.") {
			t.Errorf("issue key %v", is["key"])
		}
	}
	if len(got) != 3 || got["iperf_port"] == "" || got["iperf_target_host"] != "name_not_resolved" || got["daily_data_limit_mb"] == "" {
		t.Fatalf("issues %v", got)
	}
	if strings.Contains(string(a.body), "example.com") {
		t.Fatal("a refusal echoes a value")
	}
	if steps := b.stepLog(); slices.Contains(steps, "write") || slices.Contains(steps, "confirm") {
		t.Fatalf("steps %v", steps)
	}
}

// S02-R18: current_password is required, re-checked for the session before any write, a wrong
// one is 401 and counts toward the login lock (a body with no member too: no free oracle).
func TestS02d_PasswordRecheck(t *testing.T) {
	b := newBed(t, rootConf)
	b.clk.Advance(10 * time.Second)
	if a := b.do("POST", "/api/config", `{"iperf_port":5300}`); a.status != 400 || a.code(t) != "missing_field" {
		t.Fatalf("missing: %d %s", a.status, a.body)
	}
	for i := range 3 {
		body := `{"current_password":"wrong ` + strconv.Itoa(i) + `"}`
		if i == 0 {
			body = `{"iperf_port":5400,"current_password":"wrong"}`
		}
		if a := b.do("POST", "/api/config", body); a.status != 401 || a.code(t) != "bad_credentials" {
			t.Fatalf("wrong %d: %d %s", i, a.status, a.body)
		}
	}
	if b.st.writes != 0 || slices.Contains(b.stepLog(), "write") {
		t.Fatal("a wrong password wrote")
	}
	// the login's first lock after three failures lasts 2 s (login limiter.go firstWait): the
	// right password inside it is refused as locked, by the same limiter auth.login uses
	// (server TestP3_ConfirmCountsTowardLoginLock shows auth.login locked by re-checks).
	if a := b.do("POST", "/api/config", `{"iperf_port":5400,"current_password":"`+password+`"}`); a.status != 429 ||
		a.code(t) != "login_locked" || a.errorOf(t)["retry_after_s"] == nil {
		t.Fatalf("locked re-check: %d %s", a.status, a.body)
	}
	b.clk.Advance(5 * time.Second) // the lock ends
	if a := b.set(`"iperf_port":5300`); a.status != 200 {
		t.Fatalf("right: %d %s", a.status, a.body)
	}
	if steps := b.stepLog(); !slices.Equal(steps[len(steps)-2:], []string{"confirm", "write"}) {
		t.Fatalf("steps %v", steps)
	}
}

// S02-R19: a key the web may not write here is 403 with params.key (by name, alias or in clear);
// a name that is no key is 400 unknown_field.
func TestS02d_KeyNotWritableByWeb(t *testing.T) {
	b := newBed(t, rootConf)
	for body, key := range map[string]string{`"iperf_protocol":"udp"`: "iperf.protocol", `"mode":"router"`: "network.mode",
		`"idle_check_kbps":5`: "traffic_gate.threshold_kbps", `"clear":["iperf_reverse"]`: "iperf.reverse",
		`"iperf_port":5300,"speedtest_server_id":1`: "speedtest.server_id"} {
		a := b.set(body)
		if a.status != 403 || a.code(t) != "forbidden" || a.errorOf(t)["params"].(map[string]any)["key"] != key {
			t.Fatalf("%s: %d %s", body, a.status, a.body)
		}
	}
	if a := b.set(`"box_id":"x"`); a.status != 400 || a.code(t) != "unknown_field" {
		t.Fatalf("unknown: %d %s", a.status, a.body)
	}
	if a := b.set(`"clear":["nonsense"]`); a.status != 400 || !strings.Contains(string(a.body), `"code":"unknown_field"`) ||
		strings.Contains(string(a.body), "nonsense") {
		t.Fatalf("unknown in clear: %d %s", a.status, a.body)
	}
	if a := b.set(`"speedtest":{"iperf3_interval_min":30}`); a.status != 400 {
		t.Fatalf("nested group (not served, open point): %d %s", a.status, a.body)
	}
	if b.st.writes != 0 || slices.Contains(b.stepLog(), "confirm") {
		t.Fatalf("a refusal wrote or checked the password: %v", b.stepLog())
	}
}

// Brief 4.4: clear removes the web value (the file's or the default applies again); clearing
// the last one removes the override file (the old reset); set and clear of one key is refused.
func TestS02d_Clear(t *testing.T) {
	b := newBed(t, rootConf)
	if a := b.set(`"iperf_port":5300,"iperf_duration":20`); a.status != 200 {
		t.Fatalf("set: %d %s", a.status, a.body)
	}
	if a := b.set(`"iperf_port":5301,"clear":["iperf_port"]`); a.status != 400 {
		t.Fatalf("set and clear: %d %s", a.status, a.body)
	}
	if a := b.set(`"clear":["iperf_target_port"]`); a.status != 200 || !strings.Contains(string(a.body), `"saved_keys":["iperf_port"]`) {
		t.Fatalf("clear by alias: %d %s", a.status, a.body)
	}
	m := b.get()
	if m["iperf_port"] != 5201.0 || meta(t, m, "iperf_port")["source"] != "default" {
		t.Fatalf("after clear: %v", m["iperf_port"])
	}
	if a := b.set(`"clear":["iperf_duration","iperf_parallel"]`); a.status != 200 || !strings.Contains(string(a.body), `"saved_keys":["iperf_duration"]`) {
		t.Fatalf("clear last: %d %s", a.status, a.body)
	}
	if b.st.has || b.stepLog()[len(b.stepLog())-1] != "remove" {
		t.Fatalf("override not removed: %v", b.stepLog())
	}
	if m := b.get(); m["iperf_duration"] != 12.0 || meta(t, m, "iperf_duration")["source"] != "file" {
		t.Fatalf("root's value back: %v", m["iperf_duration"])
	}
	if b.audits[len(b.audits)-1] != "web_settings_reset:iperf_duration" {
		t.Fatalf("audit %v", b.audits)
	}
}

// RT-WEB-2's settings limit, global: at least 10 s between saves, at most 12 an hour.
func TestS02d_AreaLimit(t *testing.T) {
	b := newBed(t, rootConf)
	if a := b.set(`"iperf_port":5300`); a.status != 200 {
		t.Fatalf("first: %d %s", a.status, a.body)
	}
	b.clk.Advance(time.Second)
	a := b.do("POST", "/api/config", `{"iperf_port":5301,"current_password":"`+password+`"}`)
	if a.status != 429 || a.code(t) != "rate_limited" || a.header.Get("Retry-After") == "" {
		t.Fatalf("second within 10 s: %d %s", a.status, a.body)
	}
	for i := range 11 {
		if a := b.set(`"iperf_port":` + strconv.Itoa(5400+i)); a.status != 200 {
			t.Fatalf("save %d: %d %s", i, a.status, a.body)
		}
	}
	if a := b.set(`"iperf_port":5500`); a.status != 429 {
		t.Fatalf("13th in an hour: %d %s", a.status, a.body)
	}
}

// The store's refusals after a right password: no stick 503, another write error 500 save_failed;
// root's switch off: 409 feature_off before the password; root's bidir locks the direction.
func TestS02d_StoreAndRootRefusals(t *testing.T) {
	b := newBed(t, rootConf)
	b.st.noStick = true
	if a := b.set(`"iperf_port":5300`); a.status != 503 || a.code(t) != "unavailable" {
		t.Fatalf("no stick: %d %s", a.status, a.body)
	}
	b.st.noStick, b.st.failW = false, true
	if a := b.set(`"iperf_port":5300`); a.status != 500 || a.code(t) != "save_failed" || strings.Contains(string(a.body), "fire") {
		t.Fatalf("write error: %d %s", a.status, a.body)
	}
	off := newBed(t, "[iperf]\nduration = 12\n")
	if a := off.set(`"iperf_port":5300`); a.status != 409 || a.code(t) != "feature_off" || slices.Contains(off.stepLog(), "confirm") {
		t.Fatalf("switch off: %d %s", a.status, a.body)
	}
	if off.get()["web_settings"] != "off" {
		t.Fatal("config.get does not say the page may not set")
	}
	bidir := newBed(t, rootConf+"bidir = true\n")
	if meta(t, bidir.get(), "iperf_direction")["locked"] != true {
		t.Fatal("direction not shown locked")
	}
	if a := bidir.set(`"iperf_direction":"upload"`); a.status != 400 || !strings.Contains(string(a.body), `"code":"locked_by_file"`) {
		t.Fatalf("locked: %d %s", a.status, a.body)
	}
}

// S02-R20 (this area's part): no answer carries the password, the session cookie or the login
// hash; S02-R21: the rows are F-04e 4.17's.
func TestS02d_NoSecretAndRows(t *testing.T) {
	b := newBed(t, rootConf)
	var bodies []string
	for _, a := range []answer{b.set(`"iperf_port":5300`), b.set(`"current_password":"x"`),
		b.do("POST", "/api/config", `{"current_password":"`+password+`","box_id":1}`), b.do("GET", "/api/config", "")} {
		bodies = append(bodies, string(a.body))
	}
	for _, body := range bodies {
		if strings.Contains(body, password) || strings.Contains(body, b.cookie) || strings.Contains(body, "pbkdf2") {
			t.Fatalf("a secret in %s", body)
		}
	}
	rows := map[string]server.RouteInfo{}
	for _, r := range b.srv.Routes() {
		rows[r.ID] = r
	}
	if g := rows["config.get"]; g.Method != "GET" || g.Pattern != "/api/config" || g.Role != server.RoleOwner || g.Rate != server.RateRead {
		t.Fatalf("config.get row %+v", g)
	}
	if s := rows["config.set"]; s.Method != "POST" || s.Pattern != "/api/config" || s.Role != server.RoleOwner || s.Rate != server.RateAction {
		t.Fatalf("config.set row %+v", s)
	}
}
