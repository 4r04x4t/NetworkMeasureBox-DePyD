package redact

// KeepCurrentMark is the mark of F-04a 3.7.3 that stands for "the stored value is kept".
const KeepCurrentMark = "__KEEP_CURRENT__"

// PresenceState is the one presence flag pair of 4.8 (<key>_set, <key>_weak): never a value.
type PresenceState struct {
	Set  bool
	Weak bool
}

// WeakCheck reports whether a value of a key is on spec/config/weak-values.json or below the
// key's minimum (F-04a 3.5; injected until C-01's schema is on main).
type WeakCheck func(key, value string) bool

// State is the presence of a value: set when non-empty and not the mark; weak only when set
// and weak by the check (a nil check finds nothing weak).
func State(key, value string, weak WeakCheck) PresenceState {
	set := value != "" && value != KeepCurrentMark
	return PresenceState{Set: set, Weak: set && weak != nil && weak(key, value)}
}
