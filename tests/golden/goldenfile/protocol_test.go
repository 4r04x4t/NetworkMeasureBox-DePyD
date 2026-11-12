package goldenfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// echoAdapter is a toy adapter: kind text echoes the text upper-cased, call "count" counts its
// args, and an exchange is answered by echoing every frame to the box (the toy echo protocol of
// T-DIFF-6).
type echoAdapter struct{}

func (echoAdapter) Accepts() (kinds, calls []string) {
	return []string{KindText, KindCall, KindExchange}, []string{"upper", "count"}
}

func (echoAdapter) Run(in Input) (Output, error) {
	switch in.Kind {
	case KindText:
		return Output{Kind: EncText, Data: []byte(strings.ToUpper(string(in.Data)))}, nil
	case KindCall:
		return Output{Kind: EncJSON, Value: map[string]any{"n": len(in.Args)}}, nil
	case KindExchange:
		var out []Frame
		for _, f := range in.Frames {
			if f.Dir == DirToBox {
				out = append(out, f, Frame{Dir: DirFromBox, Data: f.Data})
			}
		}
		return Output{Kind: EncNone, Frames: out}, nil
	}
	return Output{}, ErrNotImplemented
}

func diffRoot(t *testing.T) (root, in, out string) {
	t.Helper()
	root = t.TempDir()
	in = filepath.Join(root, "build/differential/run1/in")
	if err := os.MkdirAll(in, 0o700); err != nil {
		t.Fatal(err)
	}
	return root, in, filepath.Join(root, "build/differential/run1/go.jsonl")
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunProtocolWritesOneLinePerInputInOrder(t *testing.T) {
	root, in, out := diffRoot(t)
	write(t, filepath.Join(in, "b.json"), `{"kind": "text", "call": "upper", "text": "abc"}`)
	write(t, filepath.Join(in, "a.json"), `{"kind": "call", "call": "count", "args": {"x": 1, "y": 2}}`)
	write(t, filepath.Join(in, "notes.txt"), "not an input")
	if err := RunProtocol(echoAdapter{}, "go", root, in, out); err != nil {
		t.Fatal(err)
	}
	data, _ := readTestFile(out)
	want := `{"error_kind":null,"events":null,"id":"a.json","log":null,"output":{"encoding":"json","output":{"n":2}},"side":"go"}` + "\n" +
		`{"error_kind":null,"events":null,"id":"b.json","log":null,"output":{"encoding":"utf-8","output":"ABC"},"side":"go"}` + "\n"
	if string(data) != want {
		t.Errorf("got\n%s\nwant\n%s", data, want)
	}
	lines, err := ReadLines(out, "go", []string{"a.json", "b.json"})
	if err != nil || len(lines) != 2 {
		t.Fatalf("read back: %v", err)
	}
}

// The tool stops with a usage error (exit 2) on a missing line, a line for another input, a
// duplicate line and a line that is not canonical.
func TestReadLinesRefusesBrokenOutput(t *testing.T) {
	dir := t.TempDir()
	good := `{"error_kind":null,"events":null,"id":"a.json","log":null,"output":{"encoding":"utf-8","output":"A"},"side":"c"}`
	other := strings.Replace(good, "a.json", "b.json", 1)
	cases := map[string]string{
		"missing line":  good + "\n",
		"unknown input": good + "\n" + strings.Replace(good, "a.json", "z.json", 1) + "\n",
		"duplicate":     good + "\n" + good + "\n",
		"not canonical": good + "\n" + strings.Replace(other, `"side":"c"`, `"side": "c"`, 1) + "\n",
		"other side":    good + "\n" + strings.Replace(other, `"side":"c"`, `"side":"go"`, 1) + "\n",
	}
	for name, text := range cases {
		f := filepath.Join(dir, name)
		write(t, f, text)
		if _, err := ReadLines(f, "c", []string{"a.json", "b.json"}); !errors.Is(err, ErrUsage) {
			t.Errorf("%s: %v, want a usage error", name, err)
		}
	}
	write(t, filepath.Join(dir, "ok"), good+"\n"+other+"\n")
	if _, err := ReadLines(filepath.Join(dir, "ok"), "c", []string{"a.json", "b.json"}); err != nil {
		t.Errorf("good output refused: %v", err)
	}
	// An output file above 64 MiB is refused by its size (a sparse file: no disk, no memory).
	big := filepath.Join(dir, "big")
	write(t, big, good+"\n")
	if err := os.Truncate(big, maxOutBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLines(big, "c", []string{"a.json"}); !errors.Is(err, ErrUsage) || !strings.Contains(err.Error(), "above") {
		t.Errorf("output above 64 MiB: %v", err)
	}
	if _, err := ReadLines(dir, "c", []string{"a.json"}); !errors.Is(err, ErrUsage) {
		t.Errorf("a folder as output file: %v", err)
	}
}

func TestRunProtocolRefusesPathsOutsideDiffDir(t *testing.T) {
	root, in, _ := diffRoot(t)
	for _, out := range []string{filepath.Join(root, "x.jsonl"), filepath.Join(root, "build/differential/../x.jsonl"), "/tmp/x.jsonl"} {
		if err := RunProtocol(echoAdapter{}, "go", root, in, out); !errors.Is(err, ErrUsage) {
			t.Errorf("out %s: %v, want a usage error", out, err)
		}
	}
}

func TestRunProtocolRefusesInputNotAccepted(t *testing.T) {
	root, in, out := diffRoot(t)
	write(t, filepath.Join(in, "a.json"), `{"kind": "bytes", "call": "upper", "hex": "00"}`)
	if err := RunProtocol(echoAdapter{}, "go", root, in, out); !errors.Is(err, ErrUsage) {
		t.Errorf("%v, want a usage error", err)
	}
}

// T-DIFF-6 through the protocol: the toy echo adapter against a recorded exchange gives no
// difference; a recording with a changed byte in frame 2 gives a finding naming frame 2.
func TestEchoExchangeAgainstRecording(t *testing.T) {
	root, in, out := diffRoot(t)
	write(t, filepath.Join(in, "echo.json"), `{"kind": "exchange", "role": "server", "frames": [{"dir": "to_box", "data": "6869", "note": ""}, {"dir": "from_box", "data": "6869", "note": ""}]}`)
	if err := RunProtocol(echoAdapter{}, "go", root, in, out); err != nil {
		t.Fatal(err)
	}
	lines, err := ReadLines(out, "go", []string{"echo.json"})
	if err != nil {
		t.Fatal(err)
	}
	recorded := []RawFrame{{Dir: DirToBox, Data: "6869"}, {Dir: DirFromBox, Data: "6869"}}
	if d := FrameDiffs(recorded, lines[0].Output.Frames); len(d) != 0 {
		t.Errorf("echo against its recording: %v", d)
	}
	recorded[1].Data = "686a"
	if d := FrameDiffs(recorded, lines[0].Output.Frames); len(d) != 1 || !strings.HasPrefix(d[0].Path, "frame 2") {
		t.Errorf("changed recording: %v", d)
	}
}

func TestCompareSidesClassifies(t *testing.T) {
	mk := func(side, id, text string) *Line {
		return &Line{ID: id, Side: side, Output: LineOutput{Encoding: EncText, Output: text}}
	}
	lines := map[string][]*Line{
		"python": {mk("python", "a.json", "1"), mk("python", "b.json", "x")},
		"go":     {mk("go", "a.json", "2"), mk("go", "b.json", "y")},
		"c":      {mk("c", "a.json", "2")},
	}
	accepted := map[string][]string{"python": {"a.json", "b.json"}, "go": {"a.json", "b.json"}, "c": {"a.json"}}
	inputs := []DiffInput{{ID: "a.json"}, {ID: "b.json"}}
	known := Known{"a.json": {Verdict: VerdictPythonWrong, Faults: []string{"F05-P15"}, Expected: textOut("2")}}
	res := CompareSides("g", inputs, []string{"python", "go", "c"}, lines, accepted, known)
	c := Counts(res)
	if c[ClassKnown] != 2 || c[ClassFinding] != 1 || c[ClassNotApplicable] != 1 {
		t.Errorf("counts %v: want 2 known (python against go and c on a), 1 finding (b), 1 not applicable (c on b)", c)
	}
	// The case expects 3: go and c differ from it as well, so their difference from Python is
	// theirs, a finding, not the known fault of Python.
	wrong := Known{"a.json": {Verdict: VerdictPythonWrong, Faults: []string{"F05-P15"}, Expected: textOut("3")}}
	if c := Counts(CompareSides("g", inputs, []string{"python", "go", "c"}, lines, accepted, wrong)); c[ClassKnown] != 0 || c[ClassFinding] != 3 {
		t.Errorf("counts %v: want 3 findings, no known, when the native sides miss expected too", c)
	}
	dir := t.TempDir()
	if err := WriteReport(dir, res); err != nil {
		t.Fatal(err)
	}
	sum, _ := readTestFile(filepath.Join(dir, "summary.md"))
	if !strings.Contains(string(sum), "| finding | 1 |") || !strings.Contains(string(sum), "- b.json (g)") {
		t.Errorf("summary:\n%s", sum)
	}
	tsv, _ := readTestFile(filepath.Join(dir, "report.tsv"))
	if strings.Contains(string(tsv), `"x"`) || strings.Count(string(tsv), "\n") != len(res)+1 {
		t.Errorf("report prints values or misses rows:\n%s", tsv)
	}
}

func TestKindsLine(t *testing.T) {
	line, err := KindsLine(echoAdapter{})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"calls":["count","upper"],"kinds":["call","exchange","text"]}`; string(line) != want {
		t.Errorf("%s, want %s", line, want)
	}
}

// The differential report prints no object key of an output: a key can be data (5.4).
func TestReportHashesObjectKeys(t *testing.T) {
	tree := func(text string) any {
		v, err := ParseTree([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	lines := map[string][]*Line{
		"python": {{ID: "a.json", Side: "python", Output: LineOutput{Encoding: EncJSON, Output: tree(`{"192.0.2.7": {"host.example.com": 1}}`)}}},
		"go":     {{ID: "a.json", Side: "go", Output: LineOutput{Encoding: EncJSON, Output: tree(`{"192.0.2.7": {"host.example.com": 2}}`)}}},
	}
	accepted := map[string][]string{"python": {"a.json"}, "go": {"a.json"}}
	res := CompareSides("g", []DiffInput{{ID: "a.json"}}, []string{"python", "go"}, lines, accepted, Known{})
	dir := t.TempDir()
	if err := WriteReport(dir, res); err != nil {
		t.Fatal(err)
	}
	tsv, _ := readTestFile(filepath.Join(dir, "report.tsv"))
	sum, _ := readTestFile(filepath.Join(dir, "summary.md"))
	if len(res) != 1 || strings.Contains(string(tsv)+string(sum), "192.0.2.7") || strings.Contains(string(tsv)+string(sum), "example.com") {
		t.Errorf("the report prints an object key:\n%s\n%s", tsv, sum)
	}
	if d := CompareObserved(lines["python"][0].Observed(), lines["go"][0].Observed()); len(d) != 1 || d[0].Path != "output.192.0.2.7.host.example.com" {
		t.Errorf("the gate's own path lost its keys: %v", d)
	}
}

// A length-only field must lie inside its frame on every word size: offset 2147483647 plus
// length 1 overflows int on 32-bit ARM, where the sum is negative.
func TestLengthOnlySpanInsideFrame(t *testing.T) {
	for name, span := range map[string]string{
		"sum above int32":   `{"offset": 2147483647, "length": 1, "reason": "planted"}`,
		"offset past frame": `{"offset": 4, "length": 1, "reason": "planted"}`,
		"length past frame": `{"offset": 2, "length": 3, "reason": "planted"}`,
	} {
		in := `{"kind": "exchange", "role": "client", "frames": [{"dir": "to_box", "data": "00010203", "note": "", "length_only": [` + span + `]}]}`
		if _, err := ParseInput([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ok := `{"kind": "exchange", "role": "client", "frames": [{"dir": "to_box", "data": "00010203", "note": "", "length_only": [{"offset": 2, "length": 2, "reason": "nonce"}]}]}`
	if _, err := ParseInput([]byte(ok)); err != nil {
		t.Errorf("a span at the end of the frame refused: %v", err)
	}
}

// Brief section 9: a differential input names its files as a case does, below tests/golden/inputs/
// with no symbolic link in the path. A folder on the way that is a link (to a folder outside
// inputs/) is refused before the adapter is given the path (verifier F-05a round 3, blocking 2).
func TestRunProtocolRefusesLinkedInputFolder(t *testing.T) {
	root, in, out := diffRoot(t)
	inputs := filepath.Join(root, GoldenDir, inputsDir)
	write(t, filepath.Join(inputs, "plant/own.txt"), "a value of the repository\n")
	write(t, filepath.Join(root, "hostdir/secret.txt"), "a value of the host\n")
	if err := os.Symlink(filepath.Join(root, "hostdir"), filepath.Join(inputs, "plant/link")); err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string]string{"linked folder": "plant/link/secret.txt", "missing file": "plant/none.txt"} {
		write(t, filepath.Join(in, "a.json"), `{"kind": "call", "call": "count", "file": "`+file+`"}`)
		err := RunProtocol(echoAdapter{}, "go", root, in, out)
		if !errors.Is(err, ErrUsage) {
			t.Errorf("%s: %v, want a usage error", name, err)
		}
	}
	write(t, filepath.Join(in, "a.json"), `{"kind": "call", "call": "count", "file": "plant/own.txt"}`)
	if err := RunProtocol(echoAdapter{}, "go", root, in, out); err != nil {
		t.Errorf("an input file inside inputs/ refused: %v", err)
	}
}

// A line of a side that is not python, go, c or mixed:<id> is a usage error of its own, whatever
// the order check later says (verifier F-05a round 3, minor 12).
func TestParseLineRefusesUnknownSide(t *testing.T) {
	good := `{"error_kind":null,"events":null,"id":"a.json","log":null,"output":{"encoding":"utf-8","output":"A"},"side":"SIDE"}`
	for side, ok := range map[string]bool{"go": true, "python": true, "c": true, "mixed:selftest-1": true, "rust": false, "mixed:": false, "Go": false, "mixed:Upper": false} {
		_, err := ParseLine([]byte(strings.Replace(good, "SIDE", side, 1)))
		if ok != (err == nil) || (!ok && (!errors.Is(err, ErrUsage) || !strings.Contains(err.Error(), "side"))) {
			t.Errorf("side %q: %v, want accepted %v", side, err, ok)
		}
	}
}

// The scripts read input names line by line, so a name with a new line or a space is a usage
// error, never a split input (the known limit of fix round 2, closed in round 3).
func TestInputFilesRefusesOddNames(t *testing.T) {
	for name, ok := range map[string]bool{"a.json": true, "corpus-0f1e.json": true, "a b.json": false, "a\nb.json": false, "-a.json": false, ".a.json": false} {
		root, in, out := diffRoot(t)
		write(t, filepath.Join(in, name), `{"kind": "text", "call": "upper", "text": "abc"}`)
		_, err := InputFiles(in)
		if ok != (err == nil) || (!ok && !errors.Is(err, ErrUsage)) {
			t.Errorf("%q: %v, want accepted %v", name, err, ok)
		}
		if err := RunProtocol(echoAdapter{}, "go", root, in, out); ok != (err == nil) {
			t.Errorf("%q through RunProtocol: %v, want accepted %v", name, err, ok)
		}
	}
}
