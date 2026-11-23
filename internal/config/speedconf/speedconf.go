// Package speedconf is CFG-min of package SPD-1 (brief SPD-1 R5-R7, D4): a read-only reader of
// the speed keys of nmb.conf ([iperf], the interval and limit keys of [speedtest], [data_cap]),
// each typed by its row of internal/config/schema. It is a subset of C-01's reader (F-04a 3.1-3.4)
// for the router until C-01 is built: it never writes, creates or locks anything, and it reads
// no other key.
package speedconf

import (
	"slices"
	"syscall"

	"nmb/internal/config/schema"
	"nmb/internal/statefile"
)

// State says where the values came from (F-04a 3.4.2).
type State string

// The states.
const (
	StateOK         State = "ok"         // the file was read
	StateMissing    State = "missing"    // no file (or no folder): every default
	StateUnreadable State = "unreadable" // the file is there but refused: defaults with the failsafe values
)

// Issue codes of the reader (F-04a 3.9.1); a value's own codes are those of types.go.
const (
	CodeLineTooLong        = "line_too_long"
	CodeEncoding           = "encoding"
	CodeIgnoredLine        = "ignored_line"
	CodeHeaderTrailingText = "header_trailing_text"
	CodeDuplicateKey       = "duplicate_key"
	CodeMultiline          = "multiline"
	CodeUnknownKey         = "unknown_key"
	CodeItemDropped        = "item_dropped"
)

// Issue is one finding of a read: where, and its code. It never carries the value.
type Issue struct {
	Section string `json:"section"`
	Key     string `json:"key,omitempty"`
	Line    int    `json:"line,omitempty"`
	Code    string `json:"code"`
}

// Iperf is the [iperf] keys this reader takes (schedule_cron is the runner's, not read here).
type Iperf struct {
	Enabled, AutomatedEnabled, Reverse, Bidir, ServerEnabled bool
	TargetHost                                               string // "" = not set
	TargetPort, ServerPort, Duration, Parallel               int64
	Protocol                                                 schema.IperfProtocol
	AutoDirection                                            schema.IperfAutoDirection
	ExtraServers                                             []string
}

// Speedtest is the interval and limit keys of [speedtest].
type Speedtest struct {
	Iperf3IntervalMin, OoklaIntervalMin, CloudflareIntervalMin, FastcomIntervalMin, RTRIntervalMin int64
	DailyDataLimitMB                                                                               float64 // 0 = none
}

// DataCap is every key of [data_cap].
type DataCap struct {
	Period                                                schema.DataCapPeriod
	ResetDay                                              int64
	WiredMB, WifiMB, USBMB, LAGMB                         schema.OptInt // not Set = no number
	DecisionWired, DecisionWifi, DecisionUSB, DecisionLAG string        // "", "cap" or "unlimited"
	ByType                                                map[string]int64
}

// Settings is one read.
type Settings struct {
	State State
	// Reason is the statefile reason of an unreadable file ("" otherwise).
	Reason    string
	Iperf     Iperf
	Speedtest Speedtest
	DataCap   DataCap
	Issues    []Issue
}

// Source says where the file is: the folder's path (from the profile's path constant) and the
// user that must own the folder and the file (root: the file is edited by SSH as root). The
// file's name is FileName; only this package names it (spec/files/openers.json).
type Source struct {
	Folder string
	Owner  uint32
	Ops    statefile.Ops // nil: the real system calls
}

// FileName is the settings file's name (F-04a 3.1; spec/files/openers.json lists this package as
// a reader).
const FileName = "nmb.conf"

// connectionTypes is the key whose words name the members of by_type.
const connectionTypes = "isp.connection_type"

// maxFileBytes: a larger file is unreadable (F-04a 3.1).
const maxFileBytes = 1 << 20

// groupOthersWrite: a file someone else may change is not taken (fail closed, D4).
const groupOthersWrite = 0o022

// Read reads the speed keys. It never fails: what cannot be read gives the defaults and says so.
func Read(src Source, table *schema.Table) Settings {
	data, state, reason := load(src)
	return decode(data, state, reason, table)
}

// load reads the file's bytes through checked handles: the folder and the file owned by
// src.Owner, neither writable by group or others, the file regular with one link and at most
// 1 MiB, no link followed.
func load(src Source) ([]byte, State, string) {
	ops := src.Ops
	if ops == nil {
		ops = statefile.SystemOps()
	}
	rec := &statRecorder{Ops: ops}
	dir, err := statefile.OpenRootWith(rec, "CONFIG", src.Folder, statefile.DirRule{UID: src.Owner, GID: statefile.AnyGroup})
	if err != nil {
		state, reason := absentOr(err)
		return nil, state, reason
	}
	defer func() { _ = dir.Close() }()
	data, err := dir.Read(FileName, statefile.FileRule{UID: src.Owner, GID: statefile.AnyGroup, MaxBytes: maxFileBytes})
	if err != nil {
		state, reason := absentOr(err)
		return nil, state, reason
	}
	if rec.last.Mode&groupOthersWrite != 0 {
		return nil, StateUnreadable, "writable_by_others"
	}
	return data, StateOK, ""
}

func absentOr(err error) (State, string) {
	r := statefile.ReasonOf(err)
	if r == statefile.ReasonMissing {
		return StateMissing, ""
	}
	if r == "" {
		r = statefile.ReasonIO
	}
	return StateUnreadable, string(r)
}

// statRecorder keeps the last fstat result: the file's, after a Read.
type statRecorder struct {
	statefile.Ops
	last syscall.Stat_t
}

func (s *statRecorder) Fstat(fd int, st *syscall.Stat_t) error {
	err := s.Ops.Fstat(fd, st)
	if err == nil {
		s.last = *st
	} else {
		s.last = syscall.Stat_t{Mode: groupOthersWrite}
	}
	return err
}

// CodeNoRow marks a key of this reader that the schema lacks or whose default does not parse: a
// build fault the tests catch; the key keeps its zero value.
const CodeNoRow = "no_schema_row"

// decode types the wanted keys of data over the defaults (or the failsafe values).
func decode(data []byte, state State, reason string, table *schema.Table) Settings {
	s := Settings{State: state, Reason: reason}
	var types []string
	if k, ok := table.Lookup(connectionTypes); ok {
		types = k.Allowed
	}
	fields := fieldTable(types)
	for _, f := range fields {
		k, ok := table.Lookup(f.name)
		text, _ := k.Effective()
		if state == StateUnreadable {
			text, _ = k.FailsafeValue()
		}
		if !ok {
			s.Issues = append(s.Issues, Issue{Section: f.name, Code: CodeNoRow})
			continue
		}
		if _, err := f.apply(&s, text, k); err != nil {
			s.Issues = append(s.Issues, Issue{Section: k.Section, Key: k.Key, Code: CodeNoRow})
		}
	}
	if state != StateOK {
		return s
	}
	doc := parse(data, wantedSections())
	s.Issues = append(s.Issues, doc.issues...)
	s.Issues = append(s.Issues, applyDocument(&s, doc, fields, table)...)
	return s
}

// applyDocument sets every wanted key the file has, and reports the keys it does not take.
func applyDocument(s *Settings, doc *document, fields []field, table *schema.Table) []Issue {
	var issues []Issue
	for _, section := range sortedKeys(doc.keys) {
		keys := doc.keys[section]
		for _, key := range sortedKeys(keys) {
			issues = append(issues, applyKey(s, section, key, keys[key], fields, table)...)
		}
	}
	return issues
}

// applyKey sets one key of the file: one of this reader's, a known key of another reader (C-01,
// M-04: left alone), or an unknown key (reported).
func applyKey(s *Settings, section, key string, e *entry, fields []field, table *schema.Table) []Issue {
	name := section + "." + key
	k, known := table.Lookup(name)
	i := slices.IndexFunc(fields, func(f field) bool { return f.name == name })
	switch {
	case i >= 0 && known:
		return setValue(s, fields[i], k, e)
	case !known:
		return []Issue{{Section: section, Key: key, Line: e.line, Code: CodeUnknownKey}}
	}
	return nil
}

// setValue checks one value; an invalid one keeps the default and is reported with its code.
func setValue(s *Settings, f field, k schema.Key, e *entry) []Issue {
	at := Issue{Section: k.Section, Key: k.Key, Line: e.line}
	switch {
	case e.multiline:
		at.Code = CodeMultiline
		return []Issue{at}
	case !noControl(e.value):
		at.Code = string(codeType)
		return []Issue{at}
	}
	dropped, err := f.apply(s, e.value, k)
	if err != nil {
		at.Code = codeOf(err)
		return []Issue{at}
	}
	var out []Issue
	for ; dropped > 0; dropped-- {
		out = append(out, Issue{Section: k.Section, Key: k.Key, Line: e.line, Code: CodeItemDropped})
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
