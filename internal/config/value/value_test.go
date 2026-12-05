package value

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func key(t testing.TB, tab *schema.Table, name string) schema.Key {
	t.Helper()
	k, ok := tab.Lookup(name)
	if !ok {
		t.Fatalf("no key %s", name)
	}
	return k
}

// TestTypeCases: the read forms and the refusals of the types (REQ-RM-1068, KF-0215, KF-0297).
func TestTypeCases(t *testing.T) {
	tab := schema.Load()
	cases := []struct {
		key, in, want, code string
	}{
		{"collector.enabled", "Yes", "true", ""},
		{"collector.enabled", "maybe", "", CodeType},
		{"collector.interval_min", "4", "", CodeRange},
		{"collector.interval_min", "1e3", "", CodeType},
		{"collector.interval_min", "15", "15", ""},
		{"isp.contract_down_mbps", "1000", "1000.0", ""},
		{"isp.contract_down_mbps", "nan", "", CodeType},
		{"isp.contract_down_mbps", "-1", "", CodeRange},
		{"logging.level", "debug", "DEBUG", ""},
		{"collector.case_id", "a\x01b", "", CodeControl},
		{"collector.case_id", "a\u0085b", "", CodeControl},
		{"web.port", "0", "", CodeRange},
		{"network.dns_primary", "2001:DB8::1", "2001:db8::1", ""},
		{"network.wan2_mac", "02:00:00:0A:0B:0C", "02:00:00:0a:0b:0c", ""},
		{"speedtest.mixed_engines", "rtr, ookla, bogus", "ookla,rtr", ""},
		{"network.dhcp_lease_time", "infinite", "infinite", ""},
		{"speedtest.server_id", "closest", "auto", ""},
		{"web.tls_cert", "../x", "", CodeType},
	}
	for _, c := range cases {
		r := Check(key(t, tab, c.key), c.in)
		switch {
		case c.code == "" && (!r.OK || r.Text != c.want):
			t.Errorf("%s %q: %+v, want %q", c.key, c.in, r, c.want)
		case c.code != "" && (r.OK || r.Problems[0].Code != c.code):
			t.Errorf("%s %q: %+v, want code %s", c.key, c.in, r, c.code)
		}
	}
}

// TestFormatFloat: Python's repr of a float.
func TestFormatFloat(t *testing.T) {
	for f, want := range map[float64]string{0: "0.0", 1000: "1000.0", 0.5: "0.5", 1e16: "1e+16", 1e-5: "1e-05", -2.25: "-2.25"} {
		if got := FormatFloat(f); got != want {
			t.Errorf("%v: %q, want %q", f, got, want)
		}
	}
}

// TestWeakValuesMatchSpec: the built-in weak list is spec/config/weak-values.json.
func TestWeakValuesMatchSpec(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "config", "weak-values.json"))
	if err != nil {
		t.Fatal(err)
	}
	var spec struct{ Values []string }
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(spec.Values, WeakValues()) {
		t.Fatalf("weak values %v, spec %v", WeakValues(), spec.Values)
	}
}

// TestUserAgentGrammar: RFC 9110 product and comment forms.
func TestUserAgentGrammar(t *testing.T) {
	for s, want := range map[string]bool{
		"Example/2.0": true, "Example/2.0 (X11; Linux) Other": true, "A (b (c))": true,
		"": false, " A": false, "(c) A": false, "A/": false, "A (open": false, "A\tB": false, "A(b)": false,
	} {
		if got := ValidUserAgent(s); got != want {
			t.Errorf("%q: %v, want %v", s, got, want)
		}
	}
}

// FuzzCheck: no key's check panics; an accepted value's canonical text is accepted again as
// itself (the written form reads back the same, REQ-RM-1078).
func FuzzCheck(f *testing.F) {
	tab := schema.Load()
	keys := tab.Keys()
	for _, s := range []string{"1", "true", "a,b", "192.0.2.1/24", "[]", "2m", "*/5 * * * *", "x\x00"} {
		f.Add(uint16(0), s)
	}
	f.Fuzz(func(t *testing.T, i uint16, text string) {
		k := keys[int(i)%len(keys)]
		r := Check(k, text)
		if !r.OK {
			return
		}
		again := Check(k, r.Text)
		if !again.OK || again.Text != r.Text {
			t.Fatalf("%s: %q -> %q -> %+v", k.Name, text, r.Text, again)
		}
	})
}

// SCHEDFIX2: list keys read spaces and semicolons as separators and are written with commas;
// a row that names its separators keeps them and white space.
func TestListSeparators(t *testing.T) {
	tab := schema.Load()
	for _, c := range []struct{ key, in, want string }{
		{"speedtest.mixed_engines", "iperf3 librespeed", "iperf3,librespeed"},
		{"speedtest.mixed_engines", "rtr;cloudflare  fastcom", "cloudflare,fastcom,rtr"},
		{"probe.targets", "192.0.2.53; 198.51.100.53 probe.example.test", "192.0.2.53,198.51.100.53,probe.example.test"},
		{"iperf.extra_servers", "a.example:5201 b.example:5202;c.example:5203", "a.example:5201,b.example:5202,c.example:5203"},
		{"speedtest.librespeed_servers", "https://a.example/ https://b.example/", "https://a.example/,https://b.example/"},
	} {
		r := Check(key(t, tab, c.key), c.in)
		if !r.OK || r.Text != c.want {
			t.Errorf("%s = %q: %q ok=%v %v, want %q", c.key, c.in, r.Text, r.OK, r.Problems, c.want)
		}
	}
}
