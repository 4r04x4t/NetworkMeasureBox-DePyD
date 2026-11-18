package status

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/statefile/strictjson"
)

// Reason says why a reader shows a component as unknown (F-04c 3.10.4; brief 3.11.2).
type Reason string

// The reasons.
const (
	ReasonNoAnswer    Reason = "no_answer"    // the owner did not answer within 2 s
	ReasonInvalid     Reason = "invalid"      // the answer is not a valid status record, or not the asked component's
	ReasonBootUnknown Reason = "boot_unknown" // the reader's or the record's boot is not known
	ReasonOtherBoot   Reason = "other_boot"   // the record is of another boot: no age across boots
	ReasonStale       Reason = "stale"        // older than max_age_ms in the same boot
	ReasonAhead       Reason = "ahead"        // as_of_mono is later than the reader's own clock
)

// View is what a reader shows: the record when it is known and fresh, else unknown with the
// reason (never the last value as if it were current).
type View struct {
	Known  bool
	Reason Reason
	Record Record
}

// Judge applies the reader's rule (O-F04-355, O-F04-362): unknown when the reader's own boot is
// unknown, the record's boot is another boot id, or the reader's Boot().Ms minus as_of_mono is
// above max_age_ms in the same boot (exactly max_age_ms is still fresh).
func Judge(rec Record, now clock.BootStamp, nowOK bool) View {
	unknown := func(r Reason) View { return View{Reason: r, Record: rec} }
	switch {
	case !nowOK:
		return unknown(ReasonBootUnknown)
	case rec.Boot != now.Boot:
		return unknown(ReasonOtherBoot)
	}
	age, ok := clock.Age(clock.BootStamp{Boot: rec.Boot, Ms: rec.AsOfMono}, now)
	switch {
	case !ok:
		return unknown(ReasonAhead)
	case age.Milliseconds() > rec.MaxAgeMs:
		return unknown(ReasonStale)
	}
	return View{Known: true, Record: rec}
}

// Get asks component for its record over IPC (status.get, answer within 2 s) and judges it with
// the reader's own clock. A record of another component (a process that hosts several components
// and serves the wrong publisher on a socket) is invalid, never shown as the asked one's.
func Get(ctx context.Context, clk clock.Clock, cl *ipc.Client, component string) View {
	var raw json.RawMessage
	if err := cl.Call(ctx, VerbGet, struct{}{}, &raw); err != nil {
		var e *ipc.Error
		if errors.As(err, &e) && e.Code == ipc.CodeUnavailable && e.Reason() == string(ReasonBootUnknown) {
			return View{Reason: ReasonBootUnknown}
		}
		return View{Reason: ReasonNoAnswer}
	}
	rec, err := Decode(raw)
	if err != nil || rec.Component != component {
		return View{Reason: ReasonInvalid}
	}
	now, ok := clk.Boot()
	return Judge(rec, now, ok)
}

// Decode reads a record from another process strictly: one strict JSON object with exactly the
// members of Record by their exact names (strictjson.Decode: "SEQ" is no seq), each of its type
// and grammar, the members F-04c 3.10.4 always writes present, none null, and version either
// left out or a version text. Anything else is an error, and the reader shows unknown.
func Decode(raw []byte) (Record, error) {
	if len(raw) > MaxRecordBytes {
		return Record{}, errors.New("status: record over 63 KiB")
	}
	var rec Record
	if err := strictjson.Decode(raw, &rec, strictjson.RefuseUnknown); err != nil {
		return Record{}, fmt.Errorf("status: not a status record: %w", err)
	}
	present, err := presentMembers(raw)
	if err != nil {
		return Record{}, err
	}
	if present["version"] && rec.Version == "" {
		return Record{}, errors.New("status: an empty version (a build that does not know it leaves it out)")
	}
	if err := rec.check(); err != nil {
		return Record{}, err
	}
	return rec, nil
}

// presentMembers lists the record's members and refuses a record without one of the members
// F-04c 3.10.4 always writes (a missing integer would read as 0) or with a null member (an
// unknown optional value is left out, F-04c 3.1 point 3).
func presentMembers(raw []byte) (map[string]bool, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, errors.New("status: not an object")
	}
	for _, k := range []string{"format", "component", "state", "seq", "as_of_ts", "as_of_mono", "boot",
		"max_age_ms", "level", "last_restart", "errors", "details"} {
		if _, ok := m[k]; !ok {
			return nil, errors.New("status: a required member is missing")
		}
	}
	present := make(map[string]bool, len(m))
	for k, v := range m {
		if bytes.Equal(v, []byte("null")) {
			return nil, errors.New("status: a member is null")
		}
		present[k] = true
	}
	return present, nil
}

// check is the record's grammar.
func (r Record) check() error {
	if err := r.checkCodes(); err != nil {
		return err
	}
	if err := r.checkNumbers(); err != nil {
		return err
	}
	if r.Errors == nil || len(r.Details) == 0 || r.Details[0] != '{' {
		return errors.New("status: errors or details missing")
	}
	if err := checkRestart(r.LastRestart); err != nil {
		return err
	}
	return checkErrors(r.Errors)
}

func (r Record) checkCodes() error {
	switch {
	case r.Format != Format || !componentCode(r.Component) || !slices.Contains(States(), r.State):
		return errors.New("status: format, component or state")
	case !bootStamp(r.Boot) || !versionText(r.Version) || !slices.Contains(Levels(), r.Level):
		return errors.New("status: boot, version or level")
	}
	return nil
}

func (r Record) checkNumbers() error {
	inRange := func(v, low int64) bool { return v >= low && v <= maxSafeInt }
	switch {
	case !inRange(r.Seq, 1) || !inRange(r.AsOfTS, 0) || !inRange(r.AsOfMono, 0):
		return errors.New("status: seq or as_of out of range")
	case !inRange(r.MaxAgeMs, MinMaxAge.Milliseconds()):
		return errors.New("status: max_age_ms out of range")
	case r.LevelUntilTS != nil && !inRange(*r.LevelUntilTS, 0):
		return errors.New("status: level_until_ts out of range")
	}
	return nil
}
