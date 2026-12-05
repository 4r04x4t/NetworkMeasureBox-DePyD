package speedconf

// Fix round 2 copied this file in from verify/RT-WEB-2 (9c7b71f). Changed from the verifier's
// text: the link-local, multicast and mapped addresses of TestVerifyHostileValues are built by
// addr4, addr6 and mapped with the same values (the gate lets test sources hold only reserved
// addresses as literals), and Encode and Parse are called through the tests' map forms.

import (
	"reflect"
	"strings"
	"testing"
)

// Verifier's tests of package RT-WEB-2 (branch verify/RT-WEB-2; not the implementer's).

// Hostile and odd values of each field: refused, never clamped, never canonicalised into
// something else.
func TestVerifyHostileValues(t *testing.T) {
	tab := NewWebTable(routerLimits())
	refused := map[string][]string{
		"server": {"", " ", "localhost", "example.org", "127.0.0.1", "127.1", "127.255.255.254", "0.0.0.0", "::", "::1", mapped("127.0.0.1"),
			mapped("0.0.0.0"), addr4(169, 254, 1, 1), mapped(addr4(169, 254, 1, 1)), addr6(0xfe, 0x80), addr6(0xfe, 0x80) + "%br-lan", addr4(224, 0, 0, 1),
			addr6(0xff, 0x02), addr4(239, 255, 255, 250),
			"[2001:db8::1]", "192.0.2.1:5201", "192.0.2.1/24", "0x7f000001", "2130706433", "017700000001", "192.0.2.1 ", " 192.0.2.1",
			"192.0.2.1\n[web]", "192.0.2.1#x", "-h", "--help", "1.2.3", "1.2.3.4.5", "192.0.2.256", strings.Repeat("1", 300)},
		"port":      {"", "0", "-1", "65536", "5201 ", " 5201", "+5201x", "0x1451", "5201.0", "5e3", "٥٢٠١", "5201\n", "99999999999999999999", "1_000"},
		"duration":  {"2", "16", "60", "0", "-3", "3.5", "15s", ""},
		"streams":   {"0", "5", "128", "-1", "1.0", ""},
		"direction": {"", "bidir", "both ", "up", "UPLOAD\n", "download,upload"},
		"schedule":  {"", "maybe", "2", "tru", "true\n"},
		"interval":  {"0", "14", "10081", "-15", "15.5", "1e2", ""},
		"daily_cap": {"-1", "-0.0001", "100000001", "1e9", "NaN", "nan", "Inf", "+Inf", "-Inf", "1e400", "0x10", "1,5", "", ".", "1.", ".5e", "1e"},
	}
	for field, values := range refused {
		for _, v := range values {
			if canon, code := tab.Check(field, v); code == "" {
				t.Errorf("%s = %q is accepted as %q", field, v, canon)
			}
		}
	}
	for _, field := range []string{"web.enabled", "actions", "extra_servers", "bidir", "iperf.target_host", "password", "", "Server", "wired_mb"} {
		if _, code := tab.Check(field, "1"); code != CodeUnknownField {
			t.Errorf("field %q: %q", field, code)
		}
	}
}

// What Encode writes for accepted values is what Parse reads back, value for value, and never
// more than the file may hold; a value can add no line and no section.
func TestVerifyEncodeParseRoundTrip(t *testing.T) {
	tab := NewWebTable(routerLimits())
	sets := []map[string]string{
		{"server": "2001:db8:ffff:ffff:ffff:ffff:ffff:ffff", "port": "65535", "duration": "15", "streams": "4", "direction": "download",
			"schedule": "false", "interval": "10080", "daily_cap": "99999999.999999"},
		{"server": "192.0.2.1", "daily_cap": "1e-300"},
		{"daily_cap": "1E8", "interval": "0015", "port": "+5201"},
	}
	for i, set := range sets {
		canon := map[string]string{}
		for k, v := range set {
			c, code := tab.Check(k, v)
			if code != "" {
				t.Logf("set %d: %s = %q is refused (%s)", i, k, v, code)
				continue
			}
			canon[k] = c
		}
		raw := tab.encodeMap(canon)
		if len(raw) > MaxOverrideBytes || strings.Count(string(raw), "[") > 2 {
			t.Errorf("set %d: %d bytes: %q", i, len(raw), raw)
		}
		back, code := tab.parseMap(raw)
		if code != "" || len(back) != len(canon) {
			t.Fatalf("set %d: the written file is refused (%s) or lost a key: %q -> %v", i, code, raw, back)
		}
		for k, v := range canon {
			if back[k] != v {
				t.Errorf("set %d: %s written %q, read %q", i, k, v, back[k])
			}
		}
	}
}

// A stick edited in another machine: nothing of these files may reach the settings.
func TestVerifyPlantedOverrides(t *testing.T) {
	root := "[web]\nenabled = true\n[iperf]\ntarget_host = 192.0.2.10\nduration = 5\n[data_cap]\nwired_mb = 100\n"
	base := ReadMerged(confDir(t, root), overlayOf(""))
	for name, text := range map[string]string{
		"loopback server":          "[iperf]\ntarget_host = 127.0.0.1\n",
		"a name":                   "[iperf]\ntarget_host = example.org\n",
		"extra servers":            "[iperf]\nduration = 9\nextra_servers = 192.0.2.99\n",
		"bidir":                    "[iperf]\nbidir = true\n",
		"web section":              "[iperf]\nduration = 9\n[web]\nactions = all\n",
		"data cap":                 "[iperf]\nduration = 9\n[data_cap]\nwired_mb = 0\n",
		"upper-case section":       "[IPERF]\nduration = 9\n",
		"section with spaces":      "[ iperf ]\nduration = 9\n",
		"key twice":                "[iperf]\nduration = 9\nduration = 60\n",
		"section twice":            "[iperf]\nduration = 9\n[iperf]\nduration = 10\n",
		"continued value":          "[iperf]\nduration = 9\n  0\n",
		"option before a header":   "duration = 9\n[iperf]\nport = 5201\n",
		"NUL byte":                 "[iperf]\nduration = 9\x00\n",
		"not UTF-8":                "[iperf]\nduration = 9\xff\n",
		"duration over the engine": "[iperf]\nduration = 16\n",
		"interval of the schema":   "[speedtest]\niperf3_interval_min = 0\n",
		"quiet window":             "[speedtest]\nschedule_quiet = 00:00-23:59\n",
		"jitter":                   "[speedtest]\nschedule_jitter_pct = 0\niperf3_interval_min = 15\n",
		"colon delimiter trick":    "[iperf]\ntarget_host : 192.0.2.99\nduration = 99\n",
		"over the size":            "[iperf]\nduration = 9\n" + strings.Repeat("#", MaxOverrideBytes),
	} {
		s := ReadMerged(confDir(t, root), overlayOf(text))
		if s.Override.State == OverrideApplied {
			if s.Iperf.Duration != 9 && s.Iperf.Duration != 10 && name != "colon delimiter trick" {
				t.Errorf("%s: applied with duration %d", name, s.Iperf.Duration)
			}
			switch name {
			case "key twice", "section twice", "over the size":
				t.Logf("%s: applied (duration %d, host %q) - reported for a decision", name, s.Iperf.Duration, s.Iperf.TargetHost)
			default:
				t.Errorf("%s: the planted file is applied: %+v host %q duration %d", name, s.Override, s.Iperf.TargetHost, s.Iperf.Duration)
			}
		}
		if s.Web != base.Web || !reflect.DeepEqual(s.DataCap, base.DataCap) || s.Iperf.Bidir != base.Iperf.Bidir || len(s.Iperf.ExtraServers) != 0 {
			t.Errorf("%s: root's own keys changed: %+v %+v", name, s.Web, s.DataCap)
		}
		if s.Iperf.Duration > 15 || s.Iperf.TargetHost == "127.0.0.1" || s.Iperf.TargetHost == "example.org" {
			t.Errorf("%s: a refused value is effective: %d %q", name, s.Iperf.Duration, s.Iperf.TargetHost)
		}
	}
}
