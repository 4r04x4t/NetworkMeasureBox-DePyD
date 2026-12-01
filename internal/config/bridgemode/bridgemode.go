// Package bridgemode decides the configuration store's mode in the mixed states of the migration
// (brief C-01 3.8; F-04b 3.15 points 9, 11, 14): writes or reads only, with the reason. It is a
// pure function of the built-in bridge table, the state file, nmbd's unit status and the two
// version facts; the store gathers the facts (the wiring hands it a reader of each).
package bridgemode

import "maps"

// Reasons of a reads-only mode (spec/config/codes.json) and of bridge_conflict (F-04c).
const (
	CodePythonWrites       = "python_writes"
	CodeBridgeStateInvalid = "bridge_state_invalid"

	ConflictNoStateFile     = "no_state_file"
	ConflictUnknownState    = "unknown_state"
	ConflictBridgeVersion   = "bridge_version"
	ConflictComponents      = "components_differ"
	ConflictPythonRunning   = "python_unit_running"
	ConflictVersionUnknown  = "version_unknown"
	ConflictPythonCommit    = "python_commit"
	ConflictStateUnreadable = "state_unreadable"

	WriterPython = "python"
	WriterNative = "native"
)

// State is one state of the built-in bridge.json: its version, the component map and the
// Python units it lists.
type State struct {
	Version    string
	Components map[string]string
	Units      []string
}

// Table is the built-in bridge.json.
type Table struct {
	States      map[string]State
	PythonUnits []string // every Python unit any state names (the "python" state's units)
}

// StateFile is STATE/bridge/state.json as read (strictly) by the store.
type StateFile struct {
	StateID       string
	BridgeVersion string
	Components    map[string]string
	NmbConfWriter string
	NativeVersion string
	PythonCommit  string
	PythonReader  bool
}

// Unit is one unit's status from nmbd.
type Unit struct{ Present, Masked, Active bool }

// Facts are what the store gathered.
type Facts struct {
	Table        Table
	State        *StateFile // nil: no state file
	StateErr     bool       // a state file exists but cannot be read or parsed
	Units        map[string]Unit
	UnitsKnown   bool // false: nmbd's status failed, was unknown or late (fail closed)
	OwnVersion   string
	SourceCommit string // the installed .source-commit ("" when missing)
}

// Mode is the decision.
type Mode struct {
	Writes       bool
	Code         string // python_writes or bridge_state_invalid when reading only
	Conflict     string // the bridge_conflict reason ("" for none)
	StateID      string
	PythonReader bool // a Python reader is listed: group nmb-confread, lock 0640
	TakeLock     bool // Python's lock is taken for every write (point 11)
}

// Decide is the table of brief 3.8.
func Decide(f Facts) Mode {
	if !f.UnitsKnown {
		return invalid(ConflictNoStateFile)
	}
	if f.State == nil && !f.StateErr {
		if anyPresent(f.Table.PythonUnits, f.Units) {
			return invalid(ConflictNoStateFile)
		}
		return Mode{Writes: true}
	}
	if f.StateErr {
		return invalid(ConflictStateUnreadable)
	}
	if c := check(f); c != "" {
		return invalid(c)
	}
	st := f.State
	if st.NmbConfWriter == WriterPython {
		return Mode{Code: CodePythonWrites, StateID: st.StateID, PythonReader: st.PythonReader}
	}
	return Mode{Writes: true, StateID: st.StateID, PythonReader: st.PythonReader, TakeLock: true}
}

// check is point 14 (a): the first failing check's reason, "" when the state is valid.
func check(f Facts) string {
	st := f.State
	def, ok := f.Table.States[st.StateID]
	switch {
	case !ok:
		return ConflictUnknownState
	case st.BridgeVersion != def.Version:
		return ConflictBridgeVersion
	case !maps.Equal(st.Components, def.Components):
		return ConflictComponents
	}
	for _, u := range def.Units {
		if s := f.Units[u]; s.Active || (s.Present && !s.Masked) {
			return ConflictPythonRunning
		}
	}
	switch {
	case st.NativeVersion == "" || f.OwnVersion == "" || st.NativeVersion != f.OwnVersion:
		return ConflictVersionUnknown
	case st.PythonCommit == "" || st.PythonCommit != f.SourceCommit:
		return ConflictPythonCommit
	}
	return ""
}

func invalid(conflict string) Mode {
	return Mode{Code: CodeBridgeStateInvalid, Conflict: conflict}
}

func anyPresent(units []string, status map[string]Unit) bool {
	for _, u := range units {
		if status[u].Present {
			return true
		}
	}
	return false
}
