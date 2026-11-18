// Package status is the status record of every component (F-04c 3.10.4 at 11f8cd9; brief C-03
// 3.11.2): a copy-on-write record behind an atomic pointer that the component publishes on every
// change and touches from its main loop, the verbs status.get and status.watch that serve it, and
// the reader's rule that turns a record into "unknown" when it is not fresh.
//
// What as_of means (O-F04-355): as_of_ts and as_of_mono are the moment the component last
// confirmed its state (Publish or Touch), not the moment of the answer. A healthy idle component
// keeps touching; a hung main loop stops touching and goes unknown at its readers. seq starts at 1
// in every new process; a reader tells instances apart by boot and last_restart.ts, never by seq.
package status

import (
	"encoding/json"
	"errors"
	"slices"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/statefile"
)

// ErrBootUnknown is what Record answers while the component's clock does not know the boot: a
// record cannot be stamped then, and a placeholder boot or as_of_mono would be a value that
// pretends to be one (F-04c 3.1 point 3). status.get answers unavailable with the reason
// boot_unknown, and a reader shows the component as unknown with that reason.
var ErrBootUnknown = errors.New("status: the boot stamp is not known")

// Limits and fixed values (F-04c 3.10.4, 3.12; brief 3.11.2, 3.11.3).
const (
	Format          = "nmb-status/1"
	MaxRecordBytes  = ipc.MaxPayload // 63 KiB: the record always fits a frame (O-F04-353)
	MinMaxAge       = 5 * time.Second
	MaxErrors       = 64
	MaxMembers      = 512
	MaxVersionBytes = 40
	maxSafeInt      = 1<<53 - 1
)

// State is the state of a component.
type State string

// The states.
const (
	StateStarting State = "starting"
	StateOK       State = "ok"
	StateDegraded State = "degraded"
	StateFailed   State = "failed"
	StateStopping State = "stopping"
)

// States lists every state.
func States() []State {
	return []State{StateStarting, StateOK, StateDegraded, StateFailed, StateStopping}
}

// Levels lists the log levels a record names (F-04c 3.3).
func Levels() []string { return []string{"trace", "debug", "info", "warn", "error", "crit"} }

// Restart is the reason and time of the component's last restart (F-04c 3.7.4).
type Restart struct {
	Reason string `json:"reason"`
	TS     int64  `json:"ts"`
}

// ErrorItem is one current error of the component: a code and since when.
type ErrorItem struct {
	Code    string `json:"code"`
	SinceTS int64  `json:"since_ts"`
}

// Member is one member of details, in the component's order.
type Member struct {
	Name  string
	Value any
}

// Record is the status record of F-04c 3.10.4 in its member order, plus details_cut (brief
// 3.11.3: set when details was cut to keep the record within 63 KiB).
type Record struct {
	Format       string          `json:"format"`
	Component    string          `json:"component"`
	State        State           `json:"state"`
	Seq          int64           `json:"seq"`
	AsOfTS       int64           `json:"as_of_ts"`
	AsOfMono     int64           `json:"as_of_mono"`
	Boot         string          `json:"boot"`
	MaxAgeMs     int64           `json:"max_age_ms"`
	Version      string          `json:"version,omitempty"`
	Level        string          `json:"level"`
	LevelUntilTS *int64          `json:"level_until_ts,omitempty"`
	LastRestart  Restart         `json:"last_restart"`
	Errors       []ErrorItem     `json:"errors"`
	Details      json.RawMessage `json:"details"`
	DetailsCut   bool            `json:"details_cut,omitempty"`
}

// Instance names one run of a component: its boot and the time of its last restart.
type Instance struct {
	Boot      string
	RestartTS int64
}

// Instance is the record's instance stamp (brief 3.4: the merge client keeps it with a cursor).
func (r Record) Instance() Instance { return Instance{Boot: r.Boot, RestartTS: r.LastRestart.TS} }

// code is a code of the code lists: [a-z][a-z0-9_.]{0,63}.
func code(s string) bool {
	if len(s) == 0 || len(s) > 64 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// memberName is a details member name: [a-z][a-z0-9_]{0,31}.
func memberName(s string) bool {
	return len(s) <= 32 && code(s) && !slices.Contains([]byte(s), '.')
}

func bootStamp(s string) bool {
	if len(s) != 8 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return false
		}
	}
	return true
}

func versionText(s string) bool {
	if len(s) > MaxVersionBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// checkErrors refuses more than MaxErrors items, a code outside the grammar or a negative time.
func checkErrors(items []ErrorItem) error {
	if len(items) > MaxErrors {
		return errors.New("status: more than 64 errors")
	}
	for _, e := range items {
		if !code(e.Code) || e.SinceTS < 0 || e.SinceTS > maxSafeInt {
			return errors.New("status: an error item without a code or with a bad since_ts")
		}
	}
	return nil
}

// checkRestart refuses a restart reason outside the code grammar or a bad time.
func checkRestart(r Restart) error {
	if !code(r.Reason) || r.TS < 0 || r.TS > maxSafeInt {
		return errors.New("status: last_restart needs a reason code and a time")
	}
	return nil
}

// componentCode is a component code of F-04c 3.2.
func componentCode(s string) bool { return statefile.ComponentCode(s) }
