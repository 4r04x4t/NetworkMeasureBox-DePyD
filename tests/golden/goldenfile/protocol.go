package goldenfile

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The adapter protocol, version 1 (tests/golden/ADAPTER_PROTOCOL.md).

// ProtocolVersion is the only version this code speaks.
const ProtocolVersion = "1"

// Limits of the protocol (brief section 9).
const (
	maxLineBytes = 1 << 20
	maxOutBytes  = 64 << 20
	diffDir      = "build/differential"
)

var (
	reSide = regexp.MustCompile(`^(python|go|c|mixed:[a-z0-9][a-z0-9._-]{0,63})$`)
	// reInputFile is the plain name of a differential input file: the scripts read the names line
	// by line, so a name with a new line or a space would split.
	reInputFile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\.json$`)
)

// ValidSide reports whether s is a side name of the protocol.
func ValidSide(s string) bool { return reSide.MatchString(s) }

// Line is one output line of an adapter: the input's file name, the side, the output in the
// shape of a case's expected field, the error kind, the log (nil when the side records none) and
// the capture events (Python only).
type Line struct {
	ID        string      `json:"id"`
	Side      string      `json:"side"`
	Output    LineOutput  `json:"output"`
	ErrorKind *string     `json:"error_kind"`
	Log       []LogRecord `json:"log"`
	Events    []Event     `json:"events"`
}

// LineOutput is the output part of a line.
type LineOutput struct {
	Output   any        `json:"output"`
	Encoding string     `json:"encoding"`
	Calls    []Call     `json:"calls,omitempty"`
	Frames   []RawFrame `json:"frames,omitempty"`
}

// Observed returns the line in comparable form.
func (l *Line) Observed() Observed {
	return Observed{Encoding: l.Output.Encoding, Output: l.Output.Output, ErrKind: l.ErrorKind, Log: l.Log, Calls: l.Output.Calls, Frames: l.Output.Frames}
}

// LineOf builds the line of a native output.
func LineOf(id, side string, out Output) (*Line, error) {
	o, err := ObservedOfOutput(out)
	if err != nil {
		return nil, err
	}
	return &Line{ID: id, Side: side, Output: LineOutput{Output: o.Output, Encoding: o.Encoding, Calls: o.Calls, Frames: o.Frames}, ErrorKind: o.ErrKind, Log: o.Log}, nil
}

// EncodeLine writes a line in canonical compact form.
func EncodeLine(l *Line) ([]byte, error) {
	tree, err := ToTree(l)
	if err != nil {
		return nil, err
	}
	return CanonicalLine(tree)
}

// ParseLine decodes one line strictly, requires its canonical form and checks every field: a
// line is data from another side (brief section 9), so a bad one stops the run with a usage error
// (exit 2), never a result.
func ParseLine(data []byte) (*Line, error) {
	if len(data) > maxLineBytes {
		return nil, fmt.Errorf("%w: line longer than 1 MiB", ErrUsage)
	}
	tree, err := ParseTree(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUsage, err)
	}
	canon, err := CanonicalLine(tree)
	if err != nil || !bytes.Equal(canon, data) {
		return nil, fmt.Errorf("%w: line is not canonical JSON", ErrUsage)
	}
	var l Line
	if err := decodeStrict(tree, &l); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUsage, err)
	}
	if !ValidSide(l.Side) {
		return nil, fmt.Errorf("%w: side %q", ErrUsage, l.Side)
	}
	if err := l.checkForm(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUsage, err)
	}
	return &l, nil
}

// checkForm: a line holds what a case can hold. The output matches its encoding; the error kind
// is a native kind, or "python:<type>" from side python; log records carry a level name; events
// are watched audit events; frames have a direction, hex data and the exchange limits, and no
// length-only field, because those belong to the recorded frame (5.5): a side never masks its
// own bytes.
func (l *Line) checkForm() error {
	if err := checkOutput(l.Output.Encoding, l.Output.Output, "line"); err != nil {
		return err
	}
	if k := l.ErrorKind; k != nil && !reErrKind.MatchString(*k) {
		t, python := strings.CutPrefix(*k, "python:")
		if !python || l.Side != "python" || !reTypeName.MatchString(t) {
			return fmt.Errorf("error_kind %q is not an error kind of side %s", *k, l.Side)
		}
	}
	if err := checkLog(l.Log); err != nil {
		return err
	}
	for _, e := range l.Events {
		if err := e.checkForm(); err != nil {
			return err
		}
	}
	if err := checkFrames(l.Output.Frames); err != nil {
		return err
	}
	for i, f := range l.Output.Frames {
		if len(f.LengthOnly) > 0 {
			return fmt.Errorf("frame %d carries length-only fields: only a recorded frame has them", i+1)
		}
	}
	return nil
}

// InsideDiffDir checks that p is an absolute or repository-relative path inside
// build/differential/ of root, and returns it absolute.
func InsideDiffDir(root, p string) (string, error) {
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	p = filepath.Clean(p)
	base := filepath.Join(root, filepath.FromSlash(diffDir)) + string(filepath.Separator)
	if !strings.HasPrefix(p, base) {
		return "", fmt.Errorf("%w: %s is not inside %s", ErrUsage, p, base)
	}
	return p, nil
}

// InputFiles lists the *.json files of a folder in byte order of their names; a name that is not
// plain (letters, digits, '.', '_', '-', at most 128 characters before .json) is a usage error.
func InputFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUsage, err)
	}
	var names []string
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") || !e.Type().IsRegular() {
			continue
		}
		if !reInputFile.MatchString(e.Name()) {
			return nil, fmt.Errorf("%w: input file name %q is not a plain name", ErrUsage, e.Name())
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}

// ReadInput reads and decodes one differential input file.
func ReadInput(dir, name string) (*RawInput, error) {
	data, err := readSmall(filepath.Join(dir, name))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUsage, err)
	}
	raw, err := ParseInput([]byte(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrUsage, name, err)
	}
	return raw, nil
}

// RunProtocol runs every input of inDir through a and writes one line per input to outFile, for
// side; both paths must lie inside build/differential/ of root. An input the adapter does not
// accept is a usage error: the tool sends each side only what it accepts. An input whose file
// paths are not those a case may name (below tests/golden/inputs/ of root, no symbolic link in
// the path) is a usage error too, before the adapter sees it (brief section 9).
func RunProtocol(a Adapter, side, root, inDir, outFile string) error {
	inputs := filepath.Join(root, GoldenDir, inputsDir)
	return runProtocol(a, side, root, inDir, outFile, func(raw *RawInput) error { return CheckInputFiles(inputs, raw) })
}

// runProtocol is RunProtocol with the check every input must pass first.
func runProtocol(a Adapter, side, root, inDir, outFile string, check func(*RawInput) error) error {
	in, err := InsideDiffDir(root, inDir)
	if err != nil {
		return err
	}
	out, err := InsideDiffDir(root, outFile)
	if err != nil {
		return err
	}
	names, err := InputFiles(in)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	inputs := filepath.Join(root, GoldenDir, inputsDir)
	for _, name := range names {
		line, err := runInput(a, side, in, name, inputs, check)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
		if buf.Len() > maxOutBytes {
			return fmt.Errorf("%w: output above 64 MiB", ErrUsage)
		}
	}
	return os.WriteFile(out, buf.Bytes(), 0o600)
}

func runInput(a Adapter, side, dir, name, inputs string, check func(*RawInput) error) ([]byte, error) {
	raw, err := ReadInput(dir, name)
	if err != nil {
		return nil, err
	}
	if err := check(raw); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrUsage, name, err)
	}
	in := InputOf(name, raw, inputs)
	if !accepts(a, in) {
		return nil, fmt.Errorf("%w: input %s (%s %s) is not accepted by this adapter", ErrUsage, name, in.Kind, callName(in))
	}
	out, err := a.Run(in)
	if err != nil {
		return nil, fmt.Errorf("adapter failed on %s: %w", name, err)
	}
	l, err := LineOf(name, side, out)
	if err != nil {
		return nil, err
	}
	return EncodeLine(l)
}

// ReadLines reads an adapter's output file and checks it against the inputs it was sent, in
// order: a missing line, a line for another input, a second line for one input, a line of
// another side or a line that is not canonical is a usage error (exit 2).
func ReadLines(file, side string, ids []string) ([]*Line, error) {
	data, err := readBounded(file, maxOutBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrUsage, side, err)
	}
	var lines []*Line
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), maxLineBytes+1)
	for sc.Scan() {
		l, err := ParseLine(sc.Bytes())
		if err != nil {
			return nil, fmt.Errorf("%s line %d: %w", side, len(lines)+1, err)
		}
		lines = append(lines, l)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrUsage, side, err)
	}
	return lines, checkLineOrder(lines, side, ids)
}

func checkLineOrder(lines []*Line, side string, ids []string) error {
	if len(lines) != len(ids) {
		return fmt.Errorf("%w: side %s gave %d lines for %d inputs", ErrUsage, side, len(lines), len(ids))
	}
	for i, l := range lines {
		if l.ID != ids[i] || l.Side != side {
			return fmt.Errorf("%w: side %s line %d is for %s/%s, want %s/%s", ErrUsage, side, i+1, l.Side, l.ID, side, ids[i])
		}
	}
	return nil
}

// readBounded reads a regular file of at most limit bytes; a larger file, or one that grows past
// the limit while it is read, is refused before more than limit+1 bytes are in memory.
func readBounded(path string, limit int64) ([]byte, error) {
	f, err := openFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s above %d bytes", path, limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%s above %d bytes", path, limit)
	}
	return data, err
}
