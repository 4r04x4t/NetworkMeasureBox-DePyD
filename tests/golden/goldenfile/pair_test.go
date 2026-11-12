package goldenfile

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// The lines of other sides are data (brief section 9): every field is checked, and a bad line is
// a usage error (exit 2), never a result (verifier F-05a round 2, blocking 1).
func TestParseLineRefusesBadFields(t *testing.T) {
	good := `{"error_kind":null,"events":null,"id":"a.json","log":null,"output":{"encoding":"none","frames":[{"data":"6869","dir":"to_box","note":""}],"output":null},"side":"c"}`
	if _, err := ParseLine([]byte(good)); err != nil {
		t.Fatalf("good line refused: %v", err)
	}
	many := strings.Repeat(`{"data":"00","dir":"to_box","note":""},`, maxFrames)
	bad := map[string]string{
		"direction sideways":    strings.Replace(good, `"to_box"`, `"sideways"`, 1),
		"data not hex":          strings.Replace(good, `"6869"`, `"zz"`, 1),
		"data odd length":       strings.Replace(good, `"6869"`, `"686"`, 1),
		"data upper case":       strings.Replace(good, `"6869"`, `"686A"`, 1),
		"own length-only field": strings.Replace(good, `"note":""}`, `"length_only":[{"length":2,"offset":0,"reason":"x"}],"note":""}`, 1),
		"span outside frame":    strings.Replace(good, `"note":""}`, `"length_only":[{"length":2,"offset":-5,"reason":"x"}],"note":""}`, 1),
		"more than 4096 frames": strings.Replace(good, `"frames":[`, `"frames":[`+many, 1),
		"frame above 64 KiB":    strings.Replace(good, `"6869"`, `"`+strings.Repeat("00", maxFrameBytes+1)+`"`, 1),
		"python kind from c":    strings.Replace(good, `"error_kind":null`, `"error_kind":"python:KeyError"`, 1),
		"error kind form":       strings.Replace(good, `"error_kind":null`, `"error_kind":"Not A Kind"`, 1),
		"log level":             strings.Replace(good, `"log":null`, `"log":[{"level":"TRACE","message":"m"}]`, 1),
		"unwatched event":       strings.Replace(good, `"events":null`, `"events":[{"arg":"x","event":"time.sleep"}]`, 1),
	}
	for name, line := range bad {
		if _, err := ParseLine([]byte(line)); !errors.Is(err, ErrUsage) {
			t.Errorf("%s: %v, want a usage error", name, err)
		}
	}
	python := strings.Replace(strings.Replace(good, `"side":"c"`, `"side":"python"`, 1), `"error_kind":null`, `"error_kind":"python:KeyError"`, 1)
	if _, err := ParseLine([]byte(python)); err != nil {
		t.Errorf("an unmapped exception of side python refused: %v", err)
	}
}

func frameLine(side, data string, spans []Span) *Line {
	return &Line{ID: "a.json", Side: side, Output: LineOutput{Encoding: EncNone,
		Frames: []RawFrame{{Dir: DirToBox, Data: "6869"}, {Dir: DirFromBox, Data: data, LengthOnly: spans}}}}
}

func exchangeInput(spans []Span) DiffInput {
	return DiffInput{ID: "a.json", Input: &RawInput{Kind: KindExchange, Role: RoleServer,
		Frames: []RawFrame{{Dir: DirToBox, Data: "6869"}, {Dir: DirFromBox, Data: "6869", LengthOnly: spans}}}}
}

// The pairwise result does not depend on the order of the sides, a side cannot mask its own
// bytes, and a span outside the frame never panics; only the recording's length-only fields mask.
func TestCompareSidesSymmetric(t *testing.T) {
	acc := map[string][]string{"go": {"a.json"}, "c": {"a.json"}}
	count := func(in DiffInput, sides []string, lines map[string][]*Line) (pair, rec int) {
		t.Helper()
		for _, r := range CompareSides("g", []DiffInput{in}, sides, lines, acc, Known{}) {
			if contains(r.Sides, SideRecording) {
				rec++
			} else {
				pair++
			}
		}
		return pair, rec
	}
	for name, spans := range map[string][]Span{"own span": {{0, 2, "x"}}, "span outside": {{-5, 2, "x"}}, "huge span": {{2147483647, 1, "x"}}} {
		lines := map[string][]*Line{"c": {frameLine("c", "6869", spans)}, "go": {frameLine("go", "0000", nil)}}
		p1, r1 := count(exchangeInput(nil), []string{"c", "go"}, lines)
		p2, r2 := count(exchangeInput(nil), []string{"go", "c"}, lines)
		if p1 != 1 || p2 != 1 || r1 != 1 || r2 != 1 {
			t.Errorf("%s: order c,go %d pair and %d recording results, order go,c %d and %d; want 1 and 1 each", name, p1, r1, p2, r2)
		}
	}
	nonce := exchangeInput([]Span{{0, 2, "random nonce"}})
	lines := map[string][]*Line{"c": {frameLine("c", "aaaa", nil)}, "go": {frameLine("go", "bbbb", nil)}}
	if p, r := count(nonce, []string{"c", "go"}, lines); p != 0 || r != 0 {
		t.Errorf("recorded nonce field: %d pair and %d recording results, want none", p, r)
	}
	lines["go"] = []*Line{frameLine("go", "bbbbbb", nil)}
	if p, r := count(nonce, []string{"go", "c"}, lines); p != 1 || r != 1 {
		t.Errorf("nonce of another length: %d pair and %d recording results, want 1 and 1", p, r)
	}
	// A frame beyond the recording: no recorded field there, so the side's own one masks nothing.
	third := func(side, data string, spans []Span) *Line {
		l := frameLine(side, "6869", nil)
		l.Output.Frames = append(l.Output.Frames, RawFrame{Dir: DirToBox, Data: data, LengthOnly: spans})
		return l
	}
	lines = map[string][]*Line{"c": {third("c", "6869", []Span{{0, 2, "x"}})}, "go": {third("go", "0000", nil)}}
	p1, _ := count(exchangeInput(nil), []string{"c", "go"}, lines)
	p2, _ := count(exchangeInput(nil), []string{"go", "c"}, lines)
	if p1 != 1 || p2 != 1 {
		t.Errorf("own field on a frame beyond the recording: %d and %d pair results, want 1 in each order", p1, p2)
	}
}

func TestFrameEqualFailsClosed(t *testing.T) {
	if frameEqual("zz", "zz", nil) || frameEqual("zz", "zz", []Span{{0, 1, "x"}}) {
		t.Error("data that is not hex compared equal")
	}
	if frameEqual("0001", "0102", []Span{{-1, 2, "x"}}) || frameEqual("0001", "0102", []Span{{1, 5, "x"}}) {
		t.Error("a span outside the frame masked bytes")
	}
	if !frameEqual("0001", "0002", []Span{{1, 1, "x"}}) {
		t.Error("a span inside the frame did not mask")
	}
}

func commandOut(rc int, stdout, stderr string, changed []any) Output {
	return Output{Kind: EncJSON, Value: map[string]any{PropRC: rc, PropStdout: stdout, PropStderr: stderr, PropChanged: changed}}
}

// Brief 5.5 "--help: properties only" (3.8, KF-0063): exit code, which stream holds text, the
// case folder, and the events where a side records them; never the bytes of the text.
func TestHelpComparedByProperties(t *testing.T) {
	want := jsonOut(t, `{"rc": 0, "stdout": "text", "stderr": "empty", "case_folder_changed": false}`)
	want.Encoding = EncProperties
	same := []Output{
		commandOut(0, "Usage: nmb-cli [options]\n", "", []any{}),
		commandOut(0, "usage: nmb-cli [-h] {menu,...}\n\noptions:\n  -h, --help\n", "", []any{}),
	}
	for _, out := range same {
		got, err := ObservedOfOutput(out)
		if err != nil {
			t.Fatal(err)
		}
		if d := CompareObserved(want, got); len(d) != 0 {
			t.Errorf("%q: %v", out.Value.(map[string]any)[PropStdout], d)
		}
	}
	differ := map[string]Output{
		"exit 1":                  commandOut(1, "usage\n", "", []any{}),
		"usage on stderr":         commandOut(0, "", "usage\n", []any{}),
		"nothing printed":         commandOut(0, "", "", []any{}),
		"case folder changed":     commandOut(0, "usage\n", "", []any{"state.json"}),
		"not a command result":    {Kind: EncText, Data: []byte("usage\n")},
		"a field more":            {Kind: EncJSON, Value: map[string]any{PropRC: 0, PropStdout: "u", PropStderr: "", PropChanged: []any{}, "x": 1}},
		"a refusal of the native": {Kind: EncNone, ErrKind: "refused"},
	}
	for name, out := range differ {
		got, err := ObservedOfOutput(out)
		if err != nil {
			t.Fatal(err)
		}
		if d := CompareObserved(want, got); len(d) == 0 {
			t.Errorf("%s: no difference", name)
		}
	}
	wantQuiet := jsonOut(t, `{"rc": 0, "stdout": "text", "stderr": "empty", "case_folder_changed": false, "events": 0}`)
	wantQuiet.Encoding = EncProperties
	tried := ObservedOfPython(&PythonRun{Encoding: EncJSON, Output: map[string]any{PropRC: json.Number("0"), PropStdout: "x", PropStderr: "", PropChanged: []any{}},
		Log: []LogRecord{}, Events: []Event{{Event: "os.mkdir", Arg: "/var/log/nmb", Outcome: "refused"}}}, nil)
	if d := CompareObserved(wantQuiet, tried); len(d) != 1 || d[0].Path != "output.events" {
		t.Errorf("a Python run that tried an action: %v, want one difference at output.events", d)
	}
	native, _ := ObservedOfOutput(commandOut(0, "Usage\n", "", []any{}))
	if d := CompareObserved(wantQuiet, native); len(d) != 0 {
		t.Errorf("events of a side that records none were compared: %v", d)
	}
}

// The differential use applies the same rule to a --help input, and only to it.
func TestHelpPairsInDifferential(t *testing.T) {
	mk := func(side, stdout string, rc int, events []Event) *Line {
		out, _ := ObservedOfOutput(commandOut(rc, stdout, "", []any{}))
		return &Line{ID: "a.json", Side: side, Output: LineOutput{Encoding: EncJSON, Output: out.Output}, Events: events}
	}
	help := DiffInput{ID: "a.json", Input: &RawInput{Kind: KindCommand, Command: "nmb-cli", Argv: []string{"--help"}}}
	other := DiffInput{ID: "a.json", Input: &RawInput{Kind: KindCommand, Command: "nmb-cli", Argv: []string{"menu"}}}
	acc := map[string][]string{"python": {"a.json"}, "go": {"a.json"}}
	lines := map[string][]*Line{"python": {mk("python", "usage: nmb-cli [-h]\n", 0, []Event{})}, "go": {mk("go", "Usage: nmb-cli\n", 0, nil)}}
	if res := CompareSides("cli", []DiffInput{help}, []string{"python", "go"}, lines, acc, Known{}); len(res) != 0 {
		t.Errorf("--help with other usage text: %v", res)
	}
	if res := CompareSides("cli", []DiffInput{other}, []string{"python", "go"}, lines, acc, Known{}); len(res) != 1 {
		t.Errorf("a command that is not --help was compared by properties: %v", res)
	}
	lines["go"] = []*Line{mk("go", "Usage: nmb-cli\n", 2, nil)}
	if res := CompareSides("cli", []DiffInput{help}, []string{"go", "python"}, lines, acc, Known{}); len(res) != 1 || res[0].Field != "output.rc" {
		t.Errorf("--help with another exit code: %v", res)
	}
}

// A side against the recording of an exchange: a finding, or known when the review says the
// recording (the Python version's traffic) is wrong there and the side gives expected.
func TestRecordingDifferenceKnown(t *testing.T) {
	in := exchangeInput(nil)
	acc := map[string][]string{"go": {"a.json"}, "c": {"a.json"}}
	lines := map[string][]*Line{"go": {frameLine("go", "686a", nil)}, "c": {frameLine("c", "686a", nil)}}
	want := Observed{Encoding: EncNone, Frames: []RawFrame{{Dir: DirToBox, Data: "6869"}, {Dir: DirFromBox, Data: "686a"}}}
	known := Known{"a.json": {Verdict: VerdictPythonWrong, Faults: []string{"KF-0901"}, Expected: want}}
	c := Counts(CompareSides("g", []DiffInput{in}, []string{"go", "c"}, lines, acc, known))
	if c[ClassKnown] != 2 || c[ClassFinding] != 0 {
		t.Errorf("counts %v: want the two recording differences known", c)
	}
	same := Known{"a.json": {Verdict: VerdictSame, Faults: []string{}, Expected: want}}
	if c := Counts(CompareSides("g", []DiffInput{in}, []string{"go", "c"}, lines, acc, same)); c[ClassFinding] != 2 {
		t.Errorf("counts %v: a same case makes nothing known", c)
	}
}

// The report has one column per side and the recording, then expected, class and faults (brief
// 5.5); the expected cell of a known row is the hash of the value the right side gives.
func TestReportColumnsPerSide(t *testing.T) {
	lines := map[string][]*Line{
		"python": {{ID: "a.json", Side: "python", Output: LineOutput{Encoding: EncText, Output: "1"}}},
		"go":     {{ID: "a.json", Side: "go", Output: LineOutput{Encoding: EncText, Output: "2"}}},
	}
	acc := map[string][]string{"python": {"a.json"}, "go": {"a.json"}, "c": {}}
	known := Known{"a.json": {Verdict: VerdictPythonWrong, Faults: []string{"F05-P15"}, Expected: textOut("2")}}
	res := CompareSides("g", []DiffInput{{ID: "a.json"}}, []string{"python", "go", "c"}, lines, acc, known)
	dir := t.TempDir()
	if err := WriteReport(dir, res); err != nil {
		t.Fatal(err)
	}
	data, err := readTestFile(dir + "/report.tsv")
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if rows[0] != "input\tgroup\tfield\tpython\tgo\tc\texpected\tclass\tfaults" {
		t.Fatalf("header %q", rows[0])
	}
	var knownRow, naRow []string
	for _, r := range rows[1:] {
		cells := strings.Split(r, "\t")
		switch cells[7] {
		case ClassKnown:
			knownRow = cells
		case ClassNotApplicable:
			naRow = cells
		}
	}
	if knownRow == nil || knownRow[6] != knownRow[4] || knownRow[6] == knownRow[3] || knownRow[5] != "-" || knownRow[8] != "F05-P15" {
		t.Errorf("known row %q: want expected equal to the go cell, c empty, the fault named", knownRow)
	}
	if naRow == nil || naRow[5] != "n/a" || naRow[3] != "-" {
		t.Errorf("not applicable row %q", naRow)
	}
}
