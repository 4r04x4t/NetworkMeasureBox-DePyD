package goldenfile

import (
	"fmt"
	"path/filepath"
	"sort"
	"sync"
)

// Input is what an adapter receives (brief F-05 section 6): one case input or differential input,
// decoded. File inputs are absolute paths under tests/golden/inputs/ of the repository.
type Input struct {
	// ID is the case id, or the file name of a differential input.
	ID      string
	Kind    string
	Call    string
	Args    map[string]any
	NowMS   *int64
	DB      string
	File    string
	Meminfo string
	Tree    string
	Zone    string
	Host    *Host
	Sinks   *Sinks
	Patch   []Patch
	Data    []byte
	Command string
	Argv    []string
	Frames  []Frame
	Role    string
}

// Frame is one frame of an exchange, decoded.
type Frame struct {
	Dir        string
	Data       []byte
	Note       string
	LengthOnly []Span
}

// Output is what an adapter returns: Kind is EncText, EncHex, EncJSON or EncNone; Data holds the
// bytes of a text or hex output, Value the JSON value; ErrKind is the native error kind ("" when
// the call succeeded). A nil Log is not compared; an empty one is.
type Output struct {
	Kind    string
	Data    []byte
	Value   any
	ErrKind string
	Frames  []Frame
	Calls   []Call
	Log     []LogRecord
}

// Adapter runs inputs of one group through the native code (5.5). Run returns an error only when
// the adapter could not run the input at all; a refusal of the native code is Output.ErrKind.
type Adapter interface {
	Run(in Input) (Output, error)
	// Accepts names the input kinds the adapter decodes and, for kind call, the call names.
	Accepts() (kinds, calls []string)
}

// ErrNotImplemented is what an adapter returns for an input it cannot run yet; for a gating case
// it fails the test (no silent skip).
var ErrNotImplemented = fmt.Errorf("goldenfile: not implemented")

// registry is the one piece of package state: Register is called from init functions of the
// owners' _test.go files (the API of brief section 6), before any test runs.
type registry struct {
	mu       sync.Mutex
	adapters map[string]Adapter
}

var adapters = &registry{adapters: map[string]Adapter{}}

// Register makes a an adapter of group; registering a group twice panics, because it is a
// programming error of the test binary.
func Register(group string, a Adapter) {
	adapters.mu.Lock()
	defer adapters.mu.Unlock()
	if _, dup := adapters.adapters[group]; dup {
		panic("goldenfile: adapter of group " + group + " registered twice")
	}
	adapters.adapters[group] = a
}

func lookup(group string) (Adapter, bool) {
	adapters.mu.Lock()
	defer adapters.mu.Unlock()
	a, ok := adapters.adapters[group]
	return a, ok
}

// InputOf decodes a raw input for an adapter; inputs is the folder of tests/golden/inputs/.
func InputOf(id string, raw *RawInput, inputs string) Input {
	in := Input{
		ID: id, Kind: raw.Kind, Call: raw.Call, Args: raw.Args, NowMS: raw.NowMS, Zone: raw.Zone,
		Host: raw.Host, Sinks: raw.Sinks, Patch: raw.Patch, Command: raw.Command, Argv: raw.Argv,
		Role: raw.Role,
		DB:   inputPath(inputs, raw.DB), File: inputPath(inputs, raw.File),
		Meminfo: inputPath(inputs, raw.Meminfo), Tree: inputPath(inputs, raw.Tree),
	}
	switch {
	case raw.Text != nil:
		in.Data = []byte(*raw.Text)
	case raw.Hex != nil:
		in.Data = decodeHex(*raw.Hex)
	}
	in.Frames = framesOf(raw.Frames)
	return in
}

func inputPath(inputs, rel string) string {
	if rel == "" {
		return ""
	}
	return filepath.Join(inputs, filepath.FromSlash(rel))
}

func framesOf(raw []RawFrame) []Frame {
	if raw == nil {
		return nil
	}
	out := make([]Frame, len(raw))
	for i, f := range raw {
		out[i] = Frame{Dir: f.Dir, Data: decodeHex(f.Data), Note: f.Note, LengthOnly: f.LengthOnly}
	}
	return out
}

// accepts reports whether an adapter declares the input's kind and, for calls, its call name.
func accepts(a Adapter, in Input) bool {
	kinds, calls := a.Accepts()
	if !contains(kinds, in.Kind) {
		return false
	}
	name := in.Call
	if in.Kind == KindCommand {
		name = in.Command
	}
	if in.Kind == KindExchange {
		return true
	}
	return contains(calls, name)
}

// KindsLine is the answer of an adapter to --kinds (5.5): {"calls": [...], "kinds": [...]}.
func KindsLine(a Adapter) ([]byte, error) {
	kinds, calls := a.Accepts()
	k := append([]string{}, kinds...)
	c := append([]string{}, calls...)
	sort.Strings(k)
	sort.Strings(c)
	tree, err := ToTree(map[string]any{"kinds": k, "calls": c})
	if err != nil {
		return nil, err
	}
	return CanonicalLine(tree)
}
