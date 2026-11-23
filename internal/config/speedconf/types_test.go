package speedconf

import (
	"bytes"
	"net/netip"
	"testing"

	"nmb/internal/config/schema"
)

func key(t *testing.T, name string) schema.Key {
	t.Helper()
	k, ok := table(t).Lookup(name)
	if !ok {
		t.Fatalf("no row %s", name)
	}
	return k
}

// SPD1-R7: the read forms of F-04a 3.3 (floats here); nan, inf, 1_000, non-ASCII digits refused.
func TestTypeForms(t *testing.T) {
	limit := key(t, "speedtest.daily_data_limit_mb")
	for _, ok := range []string{"0", "0.0", "5.5", "+1", "1e3", "1E+3", "2.5e-1"} {
		if _, err := parseFloat(ok, limit); err != nil {
			t.Errorf("float %q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "nan", "inf", "-1", ".5", "5.", "1e", "1_0", "0x10", "1e999", "++1", "1.2.3", "٣"} {
		if _, err := parseFloat(bad, limit); err == nil {
			t.Errorf("float %q accepted", bad)
		}
	}
}

// SPD1-R7: the int forms.
func TestIntForms(t *testing.T) {
	dur := key(t, "iperf.duration")
	for _, bad := range []string{"", "1_0", "٣", "10.0", " 10", "0x10", "99999999999999999999", "+", "-"} {
		if _, err := parseInt(bad, dur); err == nil {
			t.Errorf("int %q accepted", bad)
		}
	}
}

// SPD1-R7: the host, hostport and bool forms, and the control-character rule.
func TestHostForms(t *testing.T) {
	for _, ok := range []string{"a.test", "A.TEST.", "192.0.2.1", "2001:db8::1", "x-y.test"} {
		if _, err := parseHost(ok); err != nil {
			t.Errorf("host %q: %v", ok, err)
		}
	}
	zoned := netip.AddrFrom16([16]byte{0: 0xfe, 1: 0x80, 15: 1}).WithZone("eth0").String()
	for _, bad := range []string{"", "-a.test", "a-.test", "a..test", "a_b.test", zoned, "a test", "ä.test"} {
		if _, err := parseHost(bad); err == nil {
			t.Errorf("host %q accepted", bad)
		}
	}
	for _, bad := range []string{"a.test:0", "a.test:70000", "a.test:x", "[192.0.2.1]:80", "[2001:db8::1]", "a.test:+1"} {
		if _, err := parseHostPort(bad); err == nil {
			t.Errorf("hostport %q accepted", bad)
		}
	}
	for _, ok := range []string{"1", "yes", "TRUE", "On", "0", "no", "false", "OFF"} {
		if _, err := parseBool(ok); err != nil {
			t.Errorf("bool %q", ok)
		}
	}
	if !noControl("tab\tnot") && noControl("a\x7fb") {
		t.Error("control characters")
	}
}

// SPD1-R7: by_type is one object of known connection types with whole numbers 1..100000000.
func TestByType(t *testing.T) {
	allowed := key(t, connectionTypes).Allowed
	if m, err := parseByType([]byte(`{"fiber":1,"other":100000000}`), allowed); err != nil || len(m) != 2 {
		t.Fatalf("%v %v", m, err)
	}
	for _, bad := range []string{`[]`, `null`, `{"fiber":0}`, `{"fiber":1.5}`, `{"fiber":"1"}`, `{"cable":1}`, `{"fiber":1,"fiber":2}`,
		`{"fiber":1e3}`, `{"fiber":-1}`, `{"a":1,"b":2}`, `{"fiber":{"x":1}}`, `{}x`,
		`{"fiber":1,"docsis":1,"xdsl":1,"fwa":1,"dialup":1,"satellite":1,"ethernet":1,"other":1,"x":1}`} {
		if m, err := parseByType([]byte(bad), allowed); err == nil {
			t.Errorf("%s accepted: %v", bad, m)
		}
	}
}

func FuzzDialect(f *testing.F) {
	f.Add([]byte(fullFile))
	f.Add([]byte("[iperf]\nduration = 1\n  2\n[data_cap]\nby_type = {}\n"))
	tb := newKeyTable()
	f.Fuzz(func(t *testing.T, data []byte) {
		doc, err := parse(bytes.NewReader(data), wantedSections())
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		s := decode(doc, StateOK, "", tb)
		if s.Iperf.Duration < 3 || s.Iperf.Duration > 60 || s.Iperf.Parallel < 1 || s.Iperf.Parallel > 16 ||
			s.DataCap.ResetDay < 1 || s.DataCap.ResetDay > 28 || len(s.Iperf.ExtraServers) > 8 || len(s.DataCap.ByType) > 8 {
			t.Fatalf("a value outside its limits: %+v", s)
		}
	})
}

func FuzzByType(f *testing.F) {
	f.Add([]byte(`{"fiber":500}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, _ := parseByType(data, []string{"fiber", "xdsl"})
		for k, v := range m {
			if (k != "fiber" && k != "xdsl") || v < 1 || v > 100_000_000 {
				t.Fatalf("%s=%d", k, v)
			}
		}
	})
}
