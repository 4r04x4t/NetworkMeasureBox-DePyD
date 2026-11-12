package goldenfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
)

// The property form of a --help result (brief F-05 3.8 and 5.5, "--help: properties only").
// Python's argparse text depends on the Python version and the terminal width, and the native
// text comes from the command reference (roadmap 913), so a --help case states properties of the
// result, never its bytes: the exit code, which streams hold text, whether the case folder
// changed and, where a side records them, how many audit events the run raised (the Python
// child's events of 3.8: every recorded event is an action the capture refused or recorded).

// Properties of a command result.
const (
	PropRC      = "rc"
	PropStdout  = "stdout"
	PropStderr  = "stderr"
	PropChanged = "case_folder_changed"
	PropEvents  = "events"
	// StreamEmpty and StreamText are the values of the stdout and stderr properties.
	StreamEmpty = "empty"
	StreamText  = "text"
	maxRC       = 255
)

// IsHelp reports whether an input is a --help invocation: kind command with the argument
// "--help". Only these inputs are compared by properties, in the gate and in the differential
// use (the normalisation is never wider than the table of 5.5).
func IsHelp(in *RawInput) bool {
	return in != nil && in.Kind == KindCommand && contains(in.Argv, "--help")
}

// checkHelpForm (T-CASE-1): the expected field of a --help case has encoding properties and
// nothing but properties, and only a --help case has that encoding.
func checkHelpForm(in *RawInput, e *Expected) error {
	help := IsHelp(in)
	switch {
	case help && e.Encoding != EncProperties:
		return errors.New("a --help case is compared by properties only (brief 3.8, 5.5): expected.encoding must be properties")
	case !help && e.Encoding == EncProperties:
		return errors.New("expected.encoding properties belongs to a --help case only (brief 5.5)")
	case help && (e.Log != nil || e.Calls != nil || e.Frames != nil):
		return errors.New("the expected field of a --help case holds properties only, no log, calls or frames")
	}
	return nil
}

// checkProperties checks the expected properties of a --help case: rc (0-255), stdout and stderr
// ("empty" or "text"), case_folder_changed (true or false), and optionally events (a count).
func checkProperties(out any) error {
	obj, ok := out.(map[string]any)
	if !ok {
		return errors.New("expected.output of encoding properties must be an object")
	}
	for k := range obj {
		if !contains([]string{PropRC, PropStdout, PropStderr, PropChanged, PropEvents}, k) {
			return fmt.Errorf("expected property %q is not rc, stdout, stderr, case_folder_changed or events", k)
		}
	}
	if n, ok := intOf(obj[PropRC]); !ok || n < 0 || n > maxRC {
		return errors.New("expected property rc must be an exit code 0-255")
	}
	for _, k := range []string{PropStdout, PropStderr} {
		if s, _ := obj[k].(string); s != StreamEmpty && s != StreamText {
			return fmt.Errorf("expected property %s must be %q or %q", k, StreamEmpty, StreamText)
		}
	}
	if _, ok := obj[PropChanged].(bool); !ok {
		return errors.New("expected property case_folder_changed must be true or false")
	}
	if v, has := obj[PropEvents]; has {
		if n, ok := intOf(v); !ok || n < 0 {
			return errors.New("expected property events must be a count")
		}
	}
	return nil
}

func intOf(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(string(n), 10, 64)
	return i, err == nil
}

var errNotCommandResult = errors.New("not a command result {rc, stdout, stderr, case_folder_changed}")

// CommandProperties reduces a command result to its properties. A command result is the JSON
// object {"rc": <integer>, "stdout": <text>, "stderr": <text>, "case_folder_changed": [<path>...]}
// (ADAPTER_PROTOCOL.md), the same for every side; events counts o.Events and is absent for a side
// that records none. A result already in properties form is returned as it is.
func CommandProperties(o Observed) (map[string]any, error) {
	if o.Encoding == EncProperties {
		props, ok := o.Output.(map[string]any)
		if !ok {
			return nil, errNotCommandResult
		}
		return props, nil
	}
	obj, ok := o.Output.(map[string]any)
	if o.Encoding != EncJSON || !ok || len(obj) != 4 {
		return nil, errNotCommandResult
	}
	rc, okRC := intOf(obj[PropRC])
	stdout, okOut := obj[PropStdout].(string)
	stderr, okErr := obj[PropStderr].(string)
	changed, okChanged := obj[PropChanged].([]any)
	if !okRC || !okOut || !okErr || !okChanged {
		return nil, errNotCommandResult
	}
	props := map[string]any{
		PropRC: json.Number(strconv.FormatInt(rc, 10)), PropStdout: stream(stdout), PropStderr: stream(stderr),
		PropChanged: len(changed) > 0,
	}
	if o.Events != nil {
		props[PropEvents] = json.Number(strconv.Itoa(len(o.Events)))
	}
	return props, nil
}

func stream(s string) string {
	if s == "" {
		return StreamEmpty
	}
	return StreamText
}

// PropertiesExpected is the expected field of a --help case whose result is the intended one:
// that result's properties (a reviewer's "same", or the self-test's planted review).
func PropertiesExpected(o Observed) (*Expected, error) {
	props, err := CommandProperties(o)
	if err != nil {
		return nil, err
	}
	return &Expected{Output: props, Encoding: EncProperties, ErrorKind: o.ErrKind}, nil
}

// propertyDiffs compares got with the properties that want lists: the error kind exactly, each
// listed property exactly, and events only when got records events (the Python driver), because
// no other side observes audit events; a property a side does not record is not measured, never 0.
func propertyDiffs(want, got Observed) []Diff {
	var d []Diff
	if errText(want.ErrKind) != errText(got.ErrKind) {
		d = append(d, Diff{Path: "error_kind", Want: errText(want.ErrKind), Got: errText(got.ErrKind)})
	}
	wp, _ := want.Output.(map[string]any)
	gp, err := CommandProperties(got)
	if err != nil {
		return append(d, Diff{Path: "output", Want: "a command result", Got: err.Error()})
	}
	keys := make([]string, 0, len(wp))
	for k := range wp {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		gv, ok := gp[k]
		switch {
		case !ok && k == PropEvents:
		case !ok:
			d = append(d, Diff{Path: "output." + k, Want: describe(wp[k]), Got: "absent"})
		default:
			jsonDiffs(wp[k], gv, jsonPath{"output." + k, "output." + k}, &d)
		}
	}
	return d
}

// propertiesPair is the pairwise form of a --help input in the differential use: both results as
// properties, with events only when both sides record them. A result that is not a command
// result is left as it is, so the comparison reports it.
func propertiesPair(a, b Observed) (Observed, Observed) {
	pa, errA := CommandProperties(a)
	pb, errB := CommandProperties(b)
	if errA != nil || errB != nil {
		return a, b
	}
	pa, pb = copyMap(pa), copyMap(pb)
	_, eventsA := pa[PropEvents]
	_, eventsB := pb[PropEvents]
	if !eventsA || !eventsB {
		delete(pa, PropEvents)
		delete(pb, PropEvents)
	}
	return Observed{Encoding: EncProperties, Output: pa, ErrKind: a.ErrKind},
		Observed{Encoding: EncProperties, Output: pb, ErrKind: b.ErrKind}
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
