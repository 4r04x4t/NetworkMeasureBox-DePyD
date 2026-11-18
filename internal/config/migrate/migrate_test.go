package migrate

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"nmb/internal/config/schema"
)

func validUA(s string) bool { return s != "" && !strings.ContainsAny(s, "\r\n") && len(s) <= 512 }

// TestUserAgentCustomOnlyWithCustomMode (brief 3.9, F-04a 3.5.8, KF-0313, O-F04-148): in a
// Python file the value counts only with custom; every other case keeps the own identity and
// reports user_agent_not_custom when a string was ignored; nmb_identity is silent.
func TestUserAgentCustomOnlyWithCustomMode(t *testing.T) {
	const ua = "ExampleAgent/1.0"
	cases := []struct {
		name          string
		v             Values
		origin        Origin
		custom, ignor string
		issues        []string
	}{
		{"custom", Values{KeyUserAgent: ua, KeyUserAgentMode: " Custom "}, OriginPython, ua, "custom", nil},
		{"auto_fresh", Values{KeyUserAgent: ua, KeyUserAgentMode: "auto_fresh"}, OriginPython, "", "auto_fresh", []string{CodeUserAgentNotCustom}},
		{"preset", Values{KeyUserAgent: ua, KeyUserAgentMode: "chrome_linux"}, OriginPython, "", "preset", []string{CodeUserAgentNotCustom}},
		{"unknown word", Values{KeyUserAgent: ua, KeyUserAgentMode: "fancy"}, OriginPython, "", "other", []string{CodeUserAgentNotCustom}},
		{"no mode line", Values{KeyUserAgent: ua}, OriginPython, "", "", []string{CodeUserAgentNotCustom}},
		{"mode without value", Values{KeyUserAgentMode: "preset_x"}, OriginPython, "", "other", nil},
		{"bridge word", Values{KeyUserAgent: "NetworkMeasureBox/1.0 (python)", KeyUserAgentMode: "nmb_identity"}, OriginNative, "", "", nil},
		{"native file", Values{KeyUserAgent: ua}, OriginNative, ua, "", nil},
		{"invalid value", Values{KeyUserAgent: "bad\nagent", KeyUserAgentMode: "custom"}, OriginPython, "", "custom", []string{CodeUserAgentInvalid}},
		{"nothing", Values{}, OriginPython, "", "", nil},
	}
	for _, tc := range cases {
		r := ResolveUserAgent(tc.v, tc.origin, validUA)
		if r.Custom != tc.custom || r.ModeIgnored != tc.ignor || !slices.Equal(r.Issues, tc.issues) {
			t.Errorf("%s: %+v", tc.name, r)
		}
	}
}

// TestUserAgentModeIgnored (brief 6.3, F-04a 3.5.8, O-F04-148): the status value of a Python
// mode line: auto_fresh and custom as such, each of the ten preset keys of Python's
// USER_AGENT_PRESETS (common/user_agent.py@ad3758c:17-78, chrome_android and nmb_native
// included) preset, only an unknown word other, the bridge's nmb_identity none. The one warning
// at the first load is the store's (C-01b).
func TestUserAgentModeIgnored(t *testing.T) {
	want := map[string]string{"auto_fresh": ModeAutoFresh, " CUSTOM ": ModeCustom, "fancy": ModeOther,
		"nmb_identity": "", "chrome_android ": ModePreset}
	for _, p := range []string{"headless_chrome_linux", "headless_chrome_arm", "chrome_windows", "chrome_linux",
		"chrome_mac", "firefox_linux", "firefox_windows", "safari_mac", "chrome_android", "nmb_native"} {
		want[p] = ModePreset
	}
	for word, status := range want {
		r := ResolveUserAgent(Values{KeyUserAgent: "A/1", KeyUserAgentMode: word}, OriginPython, validUA)
		if r.ModeIgnored != status {
			t.Errorf("mode %q: status %q, want %q", word, r.ModeIgnored, status)
		}
	}
}

// TestUserAgentSetRemovesModeLine and TestUserAgentBridgeForm (brief 3.9).
func TestUserAgentSetRemovesModeLine(t *testing.T) {
	if l := LinesForSet("A/1", true, false, "x"); !l.RemoveMode || l.Mode != "" || l.Value != "A/1" {
		t.Errorf("native set: %+v", l)
	}
	if l := LinesForSet("", false, false, "x"); l.RemoveMode || l.Value != "" {
		t.Errorf("native clear without a mode line: %+v", l)
	}
}

func TestUserAgentBridgeForm(t *testing.T) {
	own := "NetworkMeasureBox/1.0 (python)"
	if l := LinesForSet("A/1", true, true, own); l.Mode != ModeCustom || l.Value != "A/1" || l.RemoveMode {
		t.Errorf("bridge set: %+v", l)
	}
	if l := LinesForSet("", true, true, own); l.Mode != ModeNMBIdentity || l.Value != own {
		t.Errorf("bridge clear: %+v", l)
	}
}

// TestClassifyKeys: the canonical [traffic_gate] line wins over its [speedtest] alias, the alias
// is used only without it; removed and compat-ignored keys are listed (F-04a 3.11.2, 3.11.3,
// O-F04-004, O-F04-143, REQ-CL-0432).
func TestClassifyKeys(t *testing.T) {
	tab := schema.Load()
	v := Values{"traffic_gate.mode": "percent", "speedtest.idle_threshold_mode": "kbps",
		"speedtest.idle_threshold_percent": "3.0", "system.sqm_algorithm": "cake", "system.data_dir": "/x",
		"web.terminal_enabled": "true", "isp.name": "x", "nothing.here": "1"}
	r := ClassifyKeys(tab, v)
	if s, _ := r.Effective(v, "traffic_gate.mode"); s != "percent" {
		t.Errorf("the canonical line must win: %q", s)
	}
	if s, ok := r.Effective(v, "traffic_gate.threshold_percent"); !ok || s != "3.0" {
		t.Errorf("the alias must be used without a canonical line: %q %v", s, ok)
	}
	if _, ok := r.Effective(v, "traffic_gate.threshold_kbps"); ok {
		t.Errorf("no line, no value")
	}
	want := KeyReport{AliasUsed: map[string]string{"traffic_gate.threshold_percent": "speedtest.idle_threshold_percent"},
		AliasIgnored: []string{"speedtest.idle_threshold_mode"}, Removed: []string{"system.sqm_algorithm"},
		Compat: []string{"system.data_dir", "web.terminal_enabled"}}
	if !reflect.DeepEqual(r, want) {
		t.Errorf("ClassifyKeys = %+v, want %+v", r, want)
	}
}

func TestAliasesToWrite(t *testing.T) {
	tab := schema.Load()
	if got := AliasesToWrite(tab, Values{}, "traffic_gate.mode", true); !slices.Equal(got, []string{"speedtest.idle_threshold_mode"}) {
		t.Errorf("with a Python reader the alias is always written: %v", got)
	}
	if got := AliasesToWrite(tab, Values{}, "traffic_gate.mode", false); len(got) != 0 {
		t.Errorf("without a Python reader only an alias the file has: %v", got)
	}
	v := Values{"speedtest.idle_threshold_mode": "kbps"}
	if got := AliasesToWrite(tab, v, "traffic_gate.mode", false); len(got) != 1 {
		t.Errorf("an alias the file has is kept equal: %v", got)
	}
}

// TestExampleTableMatchesSpec: the built-in table equals spec/config/migrate-example.json.
func TestExampleTableMatchesSpec(t *testing.T) {
	var f struct {
		Schema    string `json:"$schema"`
		Format    int    `json:"format"`
		Desc      string `json:"desc"`
		AnswerKey string `json:"answer_key"`
		Values    []struct{ Key, Kind, Value string }
	}
	if err := json.Unmarshal(readSpec(t, "migrate-example.json"), &f); err != nil {
		t.Fatal(err)
	}
	got := ExampleTable{AnswerKey: f.AnswerKey}
	for _, e := range f.Values {
		got.Values = append(got.Values, ExampleValue{Key: e.Key, Value: e.Value, Number: e.Kind == "number"})
	}
	if !reflect.DeepEqual(got, DefaultExampleTable()) {
		t.Errorf("migrate-example.json %+v differs from DefaultExampleTable", got)
	}
	if _, ok := schema.Load().Lookup(f.AnswerKey); !ok {
		t.Errorf("the answer key %s is not in keys.json (B13)", f.AnswerKey)
	}
}

// TestNoExampleCopied's migration half (decision Q2, KF-0295, brief 3.11): all five example
// values together, unanswered, give the notice; one changed value, a "true" answer or a
// missing value give none.
func TestExampleUnconfirmed(t *testing.T) {
	tab := DefaultExampleTable()
	ex := Values{"isp.name": " Example Fiber Internet ", "isp.account_id": "CUST-104928", "isp.circuit_id": "CKT-FIBER-01",
		"isp.contract_down_mbps": "1000.0", "isp.contract_up_mbps": "500"}
	if !tab.ExampleUnconfirmed(ex) {
		t.Errorf("the example's values must be asked about")
	}
	for name, change := range map[string]func(Values){
		"answered":     func(v Values) { v["isp.example_values_confirmed"] = "Yes" },
		"one changed":  func(v Values) { v["isp.contract_up_mbps"] = "250" },
		"one missing":  func(v Values) { delete(v, "isp.circuit_id") },
		"name changed": func(v Values) { v["isp.name"] = "Example Fiber" },
	} {
		v := Values{}
		for k, s := range ex {
			v[k] = s
		}
		change(v)
		if tab.ExampleUnconfirmed(v) {
			t.Errorf("%s: no notice expected", name)
		}
	}
	if n := tab.Notice(); n.Code != CodeISPExampleValues || len(n.Params) != 0 {
		t.Errorf("notice %+v", n)
	}
}

// TestTermsTimeZoneless (O-F04-147).
func TestTermsTimeZoneless(t *testing.T) {
	for in, want := range map[string]bool{"2026-01-02T03:04:05": true, "2026-01-02T03:04:05.123456": true,
		"2026-01-02T03:04:05Z": false, "2026-01-02T03:04:05+01:00": false, "2026-13-02T03:04:05": false,
		"2026-01-02 03:04:05": false, "": false, "2026-01-02T03:04:05.1": false} {
		if got := ZonelessPythonTime(in); got != want {
			t.Errorf("ZonelessPythonTime(%q) = %v", in, got)
		}
	}
	if n := TimeZoneNotice("speedtest.ookla_terms_accepted_at"); n.Code != CodeTimeZoneUnknown {
		t.Errorf("notice %+v", n)
	}
}

// TestAdminHashNeeded (F-04a 3.11.4 with 3.3 and 3.6): only a plain value the reader accepts is
// hashed. The keep mark (a Python boot-copy restore wrote it as a value, KF-0181), a value over
// 128 bytes, a line break, a control character or invalid UTF-8 is never hashed into a known
// login: the hash stays missing (generated_missing, 3.4.2) and the issue names why.
func TestAdminHashNeeded(t *testing.T) {
	for _, tc := range []struct {
		v     Values
		want  bool
		issue string
	}{
		{Values{KeyAdminPlain: "x"}, true, ""},
		{Values{KeyAdminPlain: strings.Repeat("p", 128)}, true, ""},
		{Values{KeyAdminPlain: "x", KeyAdminHash: "$pbkdf2-sha256$i=1$a$b"}, false, ""},
		{Values{KeyAdminPlain: ""}, false, ""},
		{Values{}, false, ""},
		{Values{KeyAdminPlain: "__KEEP_CURRENT__"}, false, CodeKeepMark},
		{Values{KeyAdminPlain: strings.Repeat("p", 129)}, false, CodeLength},
		{Values{KeyAdminPlain: strings.Repeat("p", 300)}, false, CodeLength},
		{Values{KeyAdminPlain: "a\nb"}, false, CodeMultiline},
		{Values{KeyAdminPlain: "a\rb"}, false, CodeMultiline},
		{Values{KeyAdminPlain: "a\x01b"}, false, CodeControlChar},
		{Values{KeyAdminPlain: "a\u0085b"}, false, CodeControlChar},
		{Values{KeyAdminPlain: "a\x7fb"}, false, CodeControlChar},
		{Values{KeyAdminPlain: "a\xffb"}, false, CodeEncoding},
	} {
		plain := tc.v[KeyAdminPlain]
		if got := AdminHashNeeded(tc.v); got != tc.want || PlainPasswordIssue(plain) != tc.issue {
			t.Errorf("AdminHashNeeded(%q) = %v, issue %q; want %v, %q", plain, got, PlainPasswordIssue(plain), tc.want, tc.issue)
		}
	}
	if k, _ := schema.Load().Lookup(KeyAdminPlain); k.MaxLen != maxPlainBytes {
		t.Errorf("the plain line's limit %d is not keys.json's %d", maxPlainBytes, k.MaxLen)
	}
}

// TestUnusablePassword: 48 characters of the alphabet; bytes at or above the rejection limit are
// skipped, so 0xff never maps to a character; a failing source is an error, never a short value.
func TestUnusablePassword(t *testing.T) {
	src := bytes.Repeat([]byte{0xff, 0x00, 0x3d, 0xf7}, 64)
	p, err := UnusablePassword(bytes.NewReader(src))
	if err != nil || len(p) != 48 || strings.Trim(p, "a9") != "" {
		t.Errorf("UnusablePassword = %q, %v", p, err)
	}
	if _, err := UnusablePassword(bytes.NewReader([]byte{1, 2, 3})); err == nil {
		t.Errorf("a short random source must fail")
	}
}

// TestNoticesMatchCodes: every notice this package gives is a notice of codes.json and names
// only the details listed there (brief 3.4, O-F04-189).
func TestNoticesMatchCodes(t *testing.T) {
	var f struct {
		Codes map[string]struct {
			Kind    string   `json:"kind"`
			Details []string `json:"details"`
		} `json:"codes"`
	}
	if err := json.Unmarshal(readSpec(t, "codes.json"), &f); err != nil {
		t.Fatal(err)
	}
	w := DefaultScheduleWords()
	notices := []Notice{
		ScheduleNotice("speedtest.schedule_cron", w.ConvertSchedule("90 minutes"), "0 * * * *"),
		ScheduleNotice("speedtest.schedule_cron", w.ConvertSchedule("0m"), "0 * * * *"),
		DefaultExampleTable().Notice(), TimeZoneNotice("speedtest.ookla_terms_accepted_at"), FullNotice(33),
	}
	for _, n := range notices {
		c, ok := f.Codes[n.Code]
		if !ok || c.Kind != "notice" {
			t.Errorf("%s is not a notice of codes.json", n.Code)
		}
		for p := range n.Params {
			if !slices.Contains(c.Details, p) {
				t.Errorf("%s: parameter %s is not a detail of codes.json %v", n.Code, p, c.Details)
			}
		}
	}
}
