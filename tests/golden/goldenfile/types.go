package goldenfile

import (
	"encoding/json"
	"errors"
	"fmt"
)

// The file form of a case (brief F-05 5.1). Every type here encodes back to exactly the tree it
// was decoded from (decodeStrict checks that), so a field that is optional carries omitempty and a
// required one does not.

// Case is one golden case file.
type Case struct {
	ID         string            `json:"id"`
	Group      string            `json:"group"`
	Owner      string            `json:"owner"`
	Phase0     []string          `json:"phase0"`
	ErrorKinds map[string]string `json:"error_kinds,omitempty"`
	Input      RawInput          `json:"input"`
	Python     *Python           `json:"python"`
	Expected   *Expected         `json:"expected"`
	Review     Review            `json:"review"`
	Provenance *Provenance       `json:"provenance"`

	// Set by the loader, never read from the file.
	path  string
	state caseState
}

// RawInput is the input object of a case or of a differential input file (5.1, input kinds).
type RawInput struct {
	Kind    string         `json:"kind"`
	Call    string         `json:"call,omitempty"`
	Args    map[string]any `json:"args,omitempty"`
	NowMS   *int64         `json:"now_ms,omitempty"`
	DB      string         `json:"db,omitempty"`
	File    string         `json:"file,omitempty"`
	Meminfo string         `json:"meminfo,omitempty"`
	Tree    string         `json:"tree,omitempty"`
	Zone    string         `json:"zone,omitempty"`
	Host    *Host          `json:"host,omitempty"`
	Sinks   *Sinks         `json:"sinks,omitempty"`
	Patch   []Patch        `json:"patch,omitempty"`
	Declare []Event        `json:"declare,omitempty"`
	Text    *string        `json:"text,omitempty"`
	Hex     *string        `json:"hex,omitempty"`
	Command string         `json:"command,omitempty"`
	Argv    []string       `json:"argv,omitempty"`
	Role    string         `json:"role,omitempty"`
	Frames  []RawFrame     `json:"frames,omitempty"`
}

// Host holds the host facts a capture freezes (5.3 point 6); a missing field takes the default
// Pi 4 profile of ADAPTER_PROTOCOL.md.
type Host struct {
	CPUs     *int             `json:"cpus,omitempty"`
	Affinity []int            `json:"affinity,omitempty"`
	PageSize *int             `json:"page_size,omitempty"`
	ClkTck   *int             `json:"clk_tck,omitempty"`
	Uname    []string         `json:"uname,omitempty"`
	Hostname *string          `json:"hostname,omitempty"`
	UID      *int             `json:"uid,omitempty"`
	GID      *int             `json:"gid,omitempty"`
	PID      *int             `json:"pid,omitempty"`
	PPID     *int             `json:"ppid,omitempty"`
	Loadavg  []json.Number    `json:"loadavg,omitempty"`
	Sysconf  map[string]int64 `json:"sysconf,omitempty"`
}

// Sinks are the answers of the recording fakes (3.9): the which table (a null path is "not
// installed"), the answers per argument vector, and the declared write sinks under /proc/sys/ or
// /sys/ whose writes are recorded and refused.
type Sinks struct {
	Which   map[string]*string `json:"which,omitempty"`
	Answers []Answer           `json:"answers,omitempty"`
	Writes  []string           `json:"writes,omitempty"`
}

// Answer is the recorded answer of one argument vector; any other vector answers exit 0 with
// empty output.
type Answer struct {
	Argv   []string `json:"argv"`
	RC     int      `json:"rc"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
}

// Patch points one constant that groups.tsv lists for the group at a path inside /tmp/case/.
type Patch struct {
	Module string `json:"module"`
	Name   string `json:"name"`
	Path   string `json:"path"`
}

// Event is an audit event: declared by a case as the behaviour under test, or recorded by the
// capture (outcome "refused" for a declared event or sink, "recorded" for a sink value).
type Event struct {
	Event   string `json:"event"`
	Arg     string `json:"arg"`
	Value   string `json:"value,omitempty"`
	Outcome string `json:"outcome,omitempty"`
}

// RawFrame is one frame of an exchange; data is lowercase hex.
type RawFrame struct {
	Dir        string `json:"dir"`
	Data       string `json:"data"`
	Note       string `json:"note"`
	LengthOnly []Span `json:"length_only,omitempty"`
}

// Span is a field of a frame compared by length only (a random nonce, for example).
type Span struct {
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	Reason string `json:"reason"`
}

// Call is one recorded call of a recording fake: the argument vector and the text given on stdin.
type Call struct {
	Argv  []string `json:"argv"`
	Stdin string   `json:"stdin"`
}

// LogRecord is one log record: the level name and the message.
type LogRecord struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

// Results use one of four encodings: "utf-8" (output is a string), "hex" (lowercase hex of
// bytes), "json" (any JSON value) and "none" (null: a result that is only an error, calls or
// frames). The expected field of a --help case has a fifth, "properties" (properties.go).

// Expected is the reviewed, intended output; ErrorKind is the native error kind, absent when the
// call succeeds.
type Expected struct {
	Output    any         `json:"output"`
	Encoding  string      `json:"encoding"`
	ErrorKind *string     `json:"error_kind,omitempty"`
	Log       []LogRecord `json:"log,omitempty"`
	Calls     []Call      `json:"calls,omitempty"`
	Frames    []RawFrame  `json:"frames,omitempty"`
}

// PythonRun is what the Python reference gave in a run: Exception is the exception type, null
// when the call returned.
type PythonRun struct {
	Output    any         `json:"output"`
	Encoding  string      `json:"encoding"`
	Exception *string     `json:"exception"`
	Log       []LogRecord `json:"log"`
	Events    []Event     `json:"events"`
	Calls     []Call      `json:"calls,omitempty"`
	Frames    []RawFrame  `json:"frames,omitempty"`
}

// RunOutput is one of the distinct outputs of a case whose runs differed, with the runs that gave
// it (5.3 point 4).
type RunOutput struct {
	Runs   []RunID   `json:"runs"`
	Python PythonRun `json:"python"`
}

// Python is the python field: one run's output, or the distinct outputs when the runs differed.
type Python struct {
	Run    *PythonRun
	Differ []RunOutput
}

type pythonDiffer struct {
	RunsDiffer []RunOutput `json:"runs_differ"`
}

// MarshalJSON writes the run, or {"runs_differ": [...]}.
func (p Python) MarshalJSON() ([]byte, error) {
	if p.Run != nil {
		return json.Marshal(p.Run)
	}
	return json.Marshal(pythonDiffer{RunsDiffer: p.Differ})
}

// UnmarshalJSON reads either form; a run that also has runs_differ is refused by decodeStrict,
// because it does not encode back.
func (p *Python) UnmarshalJSON(data []byte) error {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	if _, ok := probe["runs_differ"]; ok {
		var d pythonDiffer
		if err := strictUnmarshal(data, &d); err != nil {
			return err
		}
		if len(d.RunsDiffer) < 2 {
			return errors.New("runs_differ needs at least two distinct outputs")
		}
		p.Differ = d.RunsDiffer
		return nil
	}
	var r PythonRun
	if err := strictUnmarshal(data, &r); err != nil {
		return err
	}
	p.Run = &r
	return nil
}

// RunID is one run of a capture: the time zone and the hash seed, written as [zone, seed].
type RunID struct {
	Zone string
	Seed int
}

// MarshalJSON writes [zone, seed].
func (r RunID) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{r.Zone, r.Seed})
}

// UnmarshalJSON reads [zone, seed] with seed 0 or 1.
func (r *RunID) UnmarshalJSON(data []byte) error {
	var pair []json.RawMessage
	if err := json.Unmarshal(data, &pair); err != nil || len(pair) != 2 {
		return errors.New("a run is [zone, seed]")
	}
	if err := json.Unmarshal(pair[0], &r.Zone); err != nil {
		return fmt.Errorf("run zone: %w", err)
	}
	if err := json.Unmarshal(pair[1], &r.Seed); err != nil || (r.Seed != 0 && r.Seed != 1) {
		return errors.New("run seed must be 0 or 1")
	}
	return nil
}

// Review is the reviewer's block (section 4); the capture never writes it.
type Review struct {
	Verdict        string            `json:"verdict"`
	KF             []string          `json:"kf"`
	CheckedKF      []string          `json:"checked_kf"`
	RegisterHashes map[string]string `json:"register_hashes"`
	PythonSHA256   *string           `json:"python_sha256"`
	Register       string            `json:"register"`
	Note           string            `json:"note"`
}

// Provenance records how the python field was made: commit ids and version numbers only.
type Provenance struct {
	Ref       string  `json:"ref"`
	Python    string  `json:"python"`
	PythonPkg string  `json:"python_pkg"`
	SQLite    string  `json:"sqlite"`
	Root      string  `json:"root"`
	Snapshot  string  `json:"snapshot"`
	Host      string  `json:"host"`
	Driver    string  `json:"driver"`
	Runs      []RunID `json:"runs"`
	Stale     *Stale  `json:"stale"`
}

// Stale marks a re-capture that changed a reviewed python field (section 4 rule 7).
type Stale struct {
	Since                string `json:"since"`
	PreviousPythonSHA256 string `json:"previous_python_sha256"`
}

// Verdicts of the review (section 4).
const (
	VerdictSame          = "same"
	VerdictPythonWrong   = "python_wrong"
	VerdictOpen          = "open"
	VerdictNotComparable = "not_comparable"
)

// Input kinds (5.1).
const (
	KindCall     = "call"
	KindText     = "text"
	KindBytes    = "bytes"
	KindCommand  = "command"
	KindExchange = "exchange"
)

// Encodings of an output.
const (
	EncText = "utf-8"
	EncHex  = "hex"
	EncJSON = "json"
	EncNone = "none"
	// EncProperties is the encoding of a --help case's expected field only (brief 3.8, 5.5).
	EncProperties = "properties"
)

// Frame directions and exchange roles.
const (
	DirToBox   = "to_box"
	DirFromBox = "from_box"
	RoleClient = "client"
	RoleServer = "server"
)
