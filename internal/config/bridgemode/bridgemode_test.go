package bridgemode

import (
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

var table = Table{
	States: map[string]State{
		"s2": {Version: "3", Components: map[string]string{"speed": "native", "web": "python"}, Units: []string{"nmb-speed.service"}},
	},
	PythonUnits: []string{"nmb-speed.service", "nmb-web.service"},
}

func valid(writer string) *StateFile {
	return &StateFile{StateID: "s2", BridgeVersion: "3", Components: map[string]string{"speed": "native", "web": "python"},
		NmbConfWriter: writer, NativeVersion: "v1", PythonCommit: "abc"}
}

func facts(st *StateFile, units map[string]Unit) Facts {
	return Facts{Table: table, State: st, Units: units, UnitsKnown: true, OwnVersion: "v1", SourceCommit: "abc"}
}

var masked = map[string]Unit{"nmb-speed.service": {Present: true, Masked: true}, "nmb-web.service": {Present: true, Active: true}}

// TestBridgeModes: each row of brief 3.8 (F-04b 3.15 points 9, 11, 14).
func TestBridgeModes(t *testing.T) {
	mod := func(f func(*StateFile)) *StateFile { st := valid(WriterNative); f(st); return st }
	cases := []struct {
		name string
		f    Facts
		want Mode
	}{
		{"native box", facts(nil, map[string]Unit{}), Mode{Writes: true}},
		{"python units, no state file", facts(nil, masked), invalid(ConflictNoStateFile)},
		{"status unknown", Facts{Table: table, OwnVersion: "v1"}, invalid(ConflictNoStateFile)},
		{"state file unreadable", Facts{Table: table, StateErr: true, UnitsKnown: true}, invalid(ConflictStateUnreadable)},
		{"native writes", facts(valid(WriterNative), masked), Mode{Writes: true, StateID: "s2", TakeLock: true}},
		{"python writes", facts(valid(WriterPython), masked), Mode{Code: CodePythonWrites, StateID: "s2"}},
		{"python reader", facts(mod(func(s *StateFile) { s.PythonReader = true }), masked),
			Mode{Writes: true, StateID: "s2", TakeLock: true, PythonReader: true}},
		{"unknown state", facts(mod(func(s *StateFile) { s.StateID = "zz" }), masked), invalid(ConflictUnknownState)},
		{"bridge version", facts(mod(func(s *StateFile) { s.BridgeVersion = "2" }), masked), invalid(ConflictBridgeVersion)},
		{"components differ", facts(mod(func(s *StateFile) { s.Components["web"] = "native" }), masked), invalid(ConflictComponents)},
		{"python unit running", facts(valid(WriterNative), map[string]Unit{"nmb-speed.service": {Present: true, Masked: true, Active: true}}),
			invalid(ConflictPythonRunning)},
		{"python unit unmasked", facts(valid(WriterNative), map[string]Unit{"nmb-speed.service": {Present: true}}), invalid(ConflictPythonRunning)},
		{"native version differs", facts(mod(func(s *StateFile) { s.NativeVersion = "v0" }), masked), invalid(ConflictVersionUnknown)},
		{"native version empty", facts(mod(func(s *StateFile) { s.NativeVersion = "" }), masked), invalid(ConflictVersionUnknown)},
		{"both versions empty", Facts{Table: table, State: mod(func(s *StateFile) { s.NativeVersion = "" }), Units: masked,
			UnitsKnown: true, SourceCommit: "abc"}, invalid(ConflictVersionUnknown)},
		{"python commit changed", facts(mod(func(s *StateFile) { s.PythonCommit = "def" }), masked), invalid(ConflictPythonCommit)},
	}
	for _, c := range cases {
		if got := Decide(c.f); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
