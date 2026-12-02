package statuscode

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"nmb/internal/speed"
	"nmb/internal/speedstore"
	"nmb/internal/testbed/reserved"
)

func sp(s string) *string { return &s }
func ip(v int64) *int64   { return &v }

const mbit = 1_000_000

func okRow(down, up *int64, iface string) speedstore.Row {
	r := speedstore.Row{Status: "ok", DownBps: down, UpBps: up, Engine: "ookla"}
	if iface != "" {
		r.BoundIface = sp(iface)
	}
	return r
}

// REQ-RM-1152 / KF-0033: nothing set -> nothing judged, code 1.
func TestREQ_RM_1152_NothingSetValid(t *testing.T) {
	r := Classify(okRow(ip(1*mbit), ip(1*mbit), "eth0"), Contract{})
	if r.Code != Valid || len(r.Directions) != 0 {
		t.Fatalf("got %+v", r)
	}
}

// REQ-CL-0111 / KF-0116: the ok branch per status_codes.py:49-63.
func TestREQ_CL_0111_OKCodes(t *testing.T) {
	c := Contract{OfferedDown: 100 * mbit, OfferedUp: 50 * mbit, GuaranteedDown: 60 * mbit}
	cases := []struct {
		name  string
		row   speedstore.Row
		code  Code
		basis Basis
		dirs  []Direction
	}{
		{"above all", okRow(ip(90*mbit), ip(45*mbit), ""), Valid, BasisNone, nil},
		{"below guaranteed down", okRow(ip(59*mbit), ip(45*mbit), ""), BelowSpeed, BasisGuaranteed, []Direction{Down}},
		{"at guaranteed down", okRow(ip(60*mbit), ip(45*mbit), ""), Valid, BasisNone, nil},
		{"up below 40 % offered", okRow(ip(90*mbit), ip(20*mbit-1), ""), BelowSpeed, BasisOffered, []Direction{Up}},
		{"up at 40 % offered", okRow(ip(90*mbit), ip(20*mbit), ""), Valid, BasisNone, nil},
		{"down unmeasured not judged", okRow(nil, ip(45*mbit), ""), Valid, BasisNone, nil},
		{"wifi wins", okRow(ip(1), ip(1), "wlan0"), WiFi, BasisNone, nil},
		{"negative stored is no measurement", okRow(ip(-5), ip(45*mbit), ""), Valid, BasisNone, nil},
	}
	for _, tc := range cases {
		r := Classify(tc.row, c)
		if r.Code != tc.code || r.Basis != tc.basis || !slices.Equal(r.Directions, tc.dirs) || r.Legacy {
			t.Errorf("%s: got %+v", tc.name, r)
		}
	}
}

// New Python fault (brief 2.5): Wi-Fi only from the interface, never from the line type.
func TestWiFiFromInterfaceOnly(t *testing.T) {
	r := okRow(ip(90*mbit), ip(45*mbit), "eth0")
	r.ConnectionType = sp("wifi")
	if got := Classify(r, Contract{}).Code; got != Valid {
		t.Fatalf("Ethernet test with line type wifi: %d", got)
	}
	for name, want := range map[string]bool{"wlan0": true, "WLP3s0": true, "wl0": true, "ath0": true, "ra0": true,
		"mlan0": true, "wwan0": false, "eth0": false, "": false, " wlan1 ": true, "wlan0123456789012": false} {
		if IsWiFiIface(name) != want {
			t.Errorf("IsWiFiIface(%q) != %v", name, want)
		}
	}
}

// REQ-CL-0163 / KF-0410: the code comes from reason_code; the reason table of brief 4.3.
func TestREQ_CL_0163_ReasonTable(t *testing.T) {
	cases := []struct {
		status, reason, errText string
		code                    Code
	}{
		{"skipped_busy", "busy", "", SkippedOther},
		{"skipped_busy", "cap_reached", "other traffic on the line", SkippedNone}, // text ignored
		{"skipped_busy", "gate_not_visible", "", SkippedNone},
		{"error", "timeout", "", Timeout},
		{"error", "cycle_deadline", "", Timeout},
		{"error", "server_busy", "timed out", Error}, // text ignored
		{"weird", "", "", Error},
	}
	for _, c := range cases {
		r := speedstore.Row{Status: c.status, Error: sp(c.errText)}
		if c.reason != "" {
			r.ReasonCode = sp(c.reason)
		}
		got := Classify(r, Contract{})
		if got.Code != c.code || got.Legacy {
			t.Errorf("%s/%s: %+v", c.status, c.reason, got)
		}
	}
	for _, reason := range speed.Reasons() {
		got := Classify(speedstore.Row{Status: "error", ReasonCode: sp(string(reason))}, Contract{})
		if !got.Code.Known() {
			t.Errorf("reason %s has no known code", reason)
		}
		want := Error
		if reason == speed.ReasonTimeout {
			want = Timeout
		}
		if got.Code != want {
			t.Errorf("reason %s: %d, want %d", reason, got.Code, want)
		}
	}
}

// KF-0116 / Q2: old rows without reason_code keep Python's text rule, marked legacy.
func TestKF0116_LegacyTextRule(t *testing.T) {
	cases := []struct {
		status, errText string
		code            Code
	}{
		{"skipped_busy", "Other traffic on the line", SkippedOther},
		{"skipped_busy", "traffic not visible", SkippedNone},
		{"skipped_busy", "link in use", SkippedOther},
		{"skipped_busy", "manual mode", SkippedNone},
		{"error", "Connection Timed Out", Timeout},
		{"error", "refused", Error},
		{"error", strings.Repeat("x", 5000) + "timeout", Error}, // beyond the capped text
	}
	for _, c := range cases {
		got := Classify(speedstore.Row{Status: c.status, Error: sp(c.errText)}, Contract{})
		if got.Code != c.code || !got.Legacy {
			t.Errorf("%s %q: %+v", c.status, c.errText[:min(20, len(c.errText))], got)
		}
	}
}

// KF-0389 / KF-0054: an unknown code is not known.
func TestKF0389_UnknownCode(t *testing.T) {
	for _, c := range Codes() {
		if !c.Known() {
			t.Errorf("%d", c)
		}
	}
	for _, c := range []Code{0, 2, 8, 11, 13, 15, 255} {
		if c.Known() {
			t.Errorf("%d known", c)
		}
	}
}

// isLocalTest stands in for C-05's rule: the box WAN documentation block and 2001:db8:1::/48 are
// "local" here, every other address is not.
func isLocalTest(h string) bool {
	a, err := netip.ParseAddr(h)
	return err == nil && (reserved.BoxWAN().Contains(a) || netip.MustParsePrefix("2001:db8:1::/48").Contains(a))
}

// REQ-CL-0133, REQ-CL-0158 / KF-0107: LAN scope.
func TestREQ_CL_0133_Scope(t *testing.T) {
	lan4, lan6 := reserved.IPv4(reserved.BlockBoxWAN, 5).String(), reserved.IPv6(1, 1).String()
	cases := []struct {
		engine, host, src string
		want              Scope
	}{
		{"ookla", "", "local", ScopeLAN},
		{"iperf3", lan4 + ":5201", "", ScopeLAN},
		{"iperf3", lan4, "", ScopeLAN},
		{"iperf3", lan6, "", ScopeLAN},
		{"iperf3", "[" + lan6 + "]:5201", "", ScopeLAN},
		{"iperf3", reserved.IPv4(reserved.BlockInternet, 8).String() + ":5201", "", ScopeInternet},
		{"iperf3", reserved.Host("iperf") + ":5201", "", ScopeInternet},
		{"ookla", lan4, "", ScopeInternet},
		{"iperf3", strings.Repeat("1", 300), "", ScopeInternet},
		{"iperf3", "[" + lan6, "", ScopeInternet},
	}
	for _, c := range cases {
		r := speedstore.Row{Status: "ok", Engine: c.engine}
		if c.host != "" {
			r.ServerHost = sp(c.host)
		}
		if c.src != "" {
			r.ClientIPSource = sp(c.src)
		}
		if got := ScopeOf(r, isLocalTest); got != c.want {
			t.Errorf("%s %q %q: %s", c.engine, c.host, c.src, got)
		}
	}
	if ScopeOf(speedstore.Row{Engine: "iperf3", ServerHost: sp(lan4)}, nil) != ScopeInternet {
		t.Error("nil rule")
	}
}

func FuzzClassify(f *testing.F) {
	f.Add("ok", "", "wlan0", "[2001:db8:1::1]:1", int64(5), int64(-1), int64(3))
	f.Fuzz(func(t *testing.T, status, reason, iface, host string, down, up, need int64) {
		r := speedstore.Row{Status: status, Engine: "iperf3", DownBps: &down, UpBps: &up,
			BoundIface: &iface, ServerHost: &host, Error: &reason}
		if reason != "" {
			r.ReasonCode = &reason
		}
		res := Classify(r, Contract{OfferedDown: need, GuaranteedUp: need})
		if !res.Code.Known() {
			t.Fatalf("unknown code %d", res.Code)
		}
		if (res.Code == BelowSpeed) != (len(res.Directions) > 0) {
			t.Fatalf("directions %+v", res)
		}
		_ = ScopeOf(r, isLocalTest)
	})
}
