package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"testing"

	"nmb/internal/testbed/host"
)

// TestSecretNeverFormatted (C01-R04, brief 6.3): no text path of a Secret gives its value, also
// inside structs printed by fmt, in an unexported field, as JSON and through slog.
func TestSecretNeverFormatted(t *testing.T) {
	set := host.Secrets(t)
	value := set.New()
	s := NewSecret(value)
	type outer struct {
		Pass  Secret
		inner Secret
	}
	o := outer{Pass: s, inner: s}
	var outs []string
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%10s"} {
		outs = append(outs, fmt.Sprintf(verb, s), fmt.Sprintf(verb, o), fmt.Sprintf(verb, &o))
	}
	js, _ := json.Marshal(o)
	txt, _ := s.MarshalText()
	var logged bytes.Buffer
	slog.New(slog.NewTextHandler(&logged, nil)).Info("x", "secret", s, "outer", o)
	outs = append(outs, string(js), string(txt), logged.String(), s.String(), s.GoString())
	for i, out := range outs {
		set.Check(fmt.Sprintf("text form %d", i), []byte(out))
	}
	if s.Reveal() != value || !s.IsSet() || s.String() != "set" {
		t.Errorf("Reveal %v IsSet %v String %q", s.Reveal() == value, s.IsSet(), s.String())
	}
	if u := NewSecret(""); u.IsSet() || u.String() != "unset" || (Secret{}).Reveal() != "" {
		t.Errorf("an empty secret must be unset")
	}
	if !s.Equal(NewSecret(value)) || s.Equal(NewSecret(value+"x")) {
		t.Errorf("Equal compares the values")
	}
}

// TestTableIsImmutable: a caller that changes a returned row changes nothing in the table.
func TestTableIsImmutable(t *testing.T) {
	tab := Load()
	k, _ := tab.Lookup("speedtest.mixed_engines")
	k.Allowed[0] = "changed"
	k.Writers[0] = "collector"
	again, _ := tab.Lookup("speedtest.mixed_engines")
	if again.Allowed[0] == "changed" || again.Writers[0] == "collector" {
		t.Errorf("Lookup returned the table's own slices")
	}
	rules := tab.Rules()
	rules[0].Keys[0] = "changed"
	if tab.Rules()[0].Keys[0] == "changed" {
		t.Errorf("Rules returned the table's own slices")
	}
	l := tab.List("config_channel")
	l[0] = "changed"
	if tab.List("config_channel")[0] == "changed" {
		t.Errorf("List returned the table's own slice")
	}
}

// mixedByHandOnly: four engines in the mixed set, neither Ookla nor Fast.com among them.
func mixedByHandOnly(m []SpeedtestMixedEnginesItem) bool {
	return len(m) == 4 && !slices.Contains(m, SpeedtestMixedEnginesItemOokla) && !slices.Contains(m, SpeedtestMixedEnginesItemFastcom)
}

// TestDefaultsTyped spot-checks Defaults() against the table: typed values, never a number for
// a value that is not set (honest data).
func TestDefaultsTyped(t *testing.T) {
	d := Defaults()
	switch {
	case d.Speedtest.OoklaIntervalMin != 60 || d.Probe.PingIntervalMS != 500:
		t.Errorf("numbers: %v %v", d.Speedtest.OoklaIntervalMin, d.Probe.PingIntervalMS)
	case d.Speedtest.ServerID.Set || d.USBUplink.DailyLimitMB.Set || d.DataCap.WifiMB.Set:
		t.Errorf("auto and not-set values must be unset, never 0")
	case !mixedByHandOnly(d.Speedtest.MixedEngines): // Ookla by hand only (owner, 2026-12-03)
		t.Errorf("mixed_engines %v", d.Speedtest.MixedEngines)
	case d.Network.WifiSSID != "" || d.Network.WifiPSK.IsSet() || d.Web.AdminPasswordHash.IsSet():
		t.Errorf("generated keys have no default value")
	case d.DataCap.DecisionUSB != DataCapDecisionUSBUnset || d.ISP.ConnectionType != ISPConnectionTypeUnset:
		t.Errorf("undecided and undeclared are \"\"")
	case d.Web.TLSCert != "server.crt" || d.Logging.Level != LoggingLevelInfo:
		t.Errorf("web %q logging %q", d.Web.TLSCert, d.Logging.Level)
	}
}
