package goldenfile

import (
	"encoding/json"
	"strings"
	"testing"
)

func textOut(s string) Observed { return Observed{Encoding: EncText, Output: s} }

// T-DIFF-3: 0.0 against 0 in a CSV cell is a difference; no hidden normalisation of text.
func TestCSVZeroDecimalIsADifference(t *testing.T) {
	want := textOut("down_mbps\r\n0.0\r\n")
	for _, got := range []string{"down_mbps\r\n0\r\n", "down_mbps\n0.0\n", "\ufeffdown_mbps\r\n0.0\r\n", "down_mbps\r\n0.00\r\n"} {
		if d := CompareObserved(want, textOut(got)); len(d) == 0 {
			t.Errorf("%q passed against %q", got, "down_mbps\\r\\n0.0\\r\\n")
		}
	}
	if d := CompareObserved(want, textOut("down_mbps\r\n0.0\r\n")); len(d) != 0 {
		t.Errorf("equal text differs: %v", d)
	}
}

func jsonOut(t *testing.T, text string) Observed {
	t.Helper()
	tree, err := ParseTree([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return Observed{Encoding: EncJSON, Output: tree}
}

// T-DIFF-4: numbers in JSON figures compare as values (1 = 1.0), text never does.
func TestJSONNumbersCompareAsValues(t *testing.T) {
	want := jsonOut(t, `{"median_ms": 1, "p95": 2.68, "label": "1.0"}`)
	if d := CompareObserved(want, jsonOut(t, `{"median_ms": 1.0, "p95": 2.680, "label": "1.0"}`)); len(d) != 0 {
		t.Errorf("1 and 1.0 differ: %v", d)
	}
	for name, got := range map[string]string{
		"rounded half to even":  `{"median_ms": 1, "p95": 2.67, "label": "1.0"}`,
		"text compared as text": `{"median_ms": 1, "p95": 2.68, "label": "1"}`,
		"number as string":      `{"median_ms": "1", "p95": 2.68, "label": "1.0"}`,
		"missing key":           `{"median_ms": 1, "label": "1.0"}`,
		"extra key":             `{"median_ms": 1, "p95": 2.68, "label": "1.0", "x": null}`,
	} {
		if d := CompareObserved(want, jsonOut(t, got)); len(d) == 0 {
			t.Errorf("%s: no difference", name)
		}
	}
}

// A Go value is compared through its JSON form: a float64 from the native code equals the
// decimal of the expected file exactly when their values are equal.
func TestNativeValueComparesByValue(t *testing.T) {
	want := jsonOut(t, `{"mean": 0.13, "n": 20}`)
	got, err := ObservedOfOutput(Output{Kind: EncJSON, Value: map[string]any{"mean": 0.13, "n": 20}})
	if err != nil {
		t.Fatal(err)
	}
	if d := CompareObserved(want, got); len(d) != 0 {
		t.Errorf("%v", d)
	}
	got, _ = ObservedOfOutput(Output{Kind: EncJSON, Value: map[string]any{"mean": 0.12, "n": 20}})
	if d := CompareObserved(want, got); len(d) != 1 || d[0].Path != "output.mean" {
		t.Errorf("want one difference at output.mean, got %v", d)
	}
}

func TestErrorKindAndCallsAndLog(t *testing.T) {
	refused := "refused"
	want := Observed{Encoding: EncNone, ErrKind: &refused,
		Calls: []Call{{Argv: []string{"nft", "-f", "-"}, Stdin: "table inet nmb_guard {}\n"}},
		Log:   []LogRecord{{Level: "WARNING", Message: "bad value"}}}
	got := want
	if d := CompareObserved(want, got); len(d) != 0 {
		t.Fatalf("equal results differ: %v", d)
	}
	got.ErrKind = nil
	got.Calls = []Call{{Argv: []string{"nft", "-f", "-"}, Stdin: "table inet nmb_guard { }\n"}}
	got.Log = nil
	d := CompareObserved(want, got)
	if len(d) != 3 {
		t.Errorf("want error kind, calls and log differences, got %v", d)
	}
	python := ObservedOfPython(&PythonRun{Encoding: EncNone, Exception: strptr("ValueError")}, map[string]string{"ValueError": "refused"})
	if *python.ErrKind != "refused" {
		t.Errorf("mapped exception %s", *python.ErrKind)
	}
	unmapped := ObservedOfPython(&PythonRun{Encoding: EncNone, Exception: strptr("KeyError")}, nil)
	if *unmapped.ErrKind != "python:KeyError" {
		t.Errorf("unmapped exception %s", *unmapped.ErrKind)
	}
}

func strptr(s string) *string { return &s }

func frames(t *testing.T, spec string) []RawFrame {
	t.Helper()
	var out []RawFrame
	if err := json.Unmarshal([]byte(spec), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// T-DIFF-6, the comparison part: frame by frame, in order, direction and bytes exact except a
// listed length-only field.
func TestExchangeFramesCompared(t *testing.T) {
	recorded := `[{"dir":"to_box","data":"68656c6c6f","note":""},{"dir":"from_box","data":"68656c6c6f","note":""},{"dir":"to_box","data":"6279","note":""}]`
	want := frames(t, recorded)
	if d := FrameDiffs(want, frames(t, recorded)); len(d) != 0 {
		t.Fatalf("equal frames differ: %v", d)
	}
	bad := map[string]string{
		"changed byte in frame 2": strings.Replace(recorded, `"from_box","data":"68656c6c6f"`, `"from_box","data":"68656c6c70"`, 1),
		"missing frame":           `[{"dir":"to_box","data":"68656c6c6f","note":""},{"dir":"from_box","data":"68656c6c6f","note":""}]`,
		"extra frame":             strings.TrimSuffix(recorded, "]") + `,{"dir":"from_box","data":"6279","note":""}]`,
		"swapped order":           `[{"dir":"from_box","data":"68656c6c6f","note":""},{"dir":"to_box","data":"68656c6c6f","note":""},{"dir":"to_box","data":"6279","note":""}]`,
		"changed direction":       strings.Replace(recorded, `"to_box","data":"6279"`, `"from_box","data":"6279"`, 1),
	}
	for name, spec := range bad {
		d := FrameDiffs(want, frames(t, spec))
		if len(d) == 0 {
			t.Errorf("%s: no difference", name)
		}
		if name == "changed byte in frame 2" && (len(d) != 1 || !strings.HasPrefix(d[0].Path, "frame 2")) {
			t.Errorf("changed byte: want a finding naming frame 2, got %v", d)
		}
	}
	nonce := frames(t, `[{"dir":"from_box","data":"00112233","note":"","length_only":[{"offset":1,"length":2,"reason":"random nonce"}]}]`)
	if d := FrameDiffs(nonce, frames(t, `[{"dir":"from_box","data":"00aabb33","note":""}]`)); len(d) != 0 {
		t.Errorf("length-only field with other bytes, same length: %v", d)
	}
	if d := FrameDiffs(nonce, frames(t, `[{"dir":"from_box","data":"00aabbcc33","note":""}]`)); len(d) == 0 {
		t.Error("length-only field with another length passed")
	}
	// Another length with every byte at a shared offset equal outside the field (verifier F-05a
	// round 3, blocking 3): only the length rule can see these, and a shorter frame must not panic.
	for _, data := range []string{"00aabb3344", "0011223344", "00aabb", "001122"} {
		if d := FrameDiffs(nonce, frames(t, `[{"dir":"from_box","data":"`+data+`","note":""}]`)); len(d) != 1 || d[0].Path != "frame 1 data" {
			t.Errorf("%s against the nonce frame 00112233: %v, want one finding on frame 1 data", data, d)
		}
	}
	if d := FrameDiffs(nonce, frames(t, `[{"dir":"from_box","data":"01112233","note":""}]`)); len(d) == 0 {
		t.Error("a byte outside the length-only field changed and passed")
	}
}

// A native text output that is not valid UTF-8 is kept as its bytes in hex, so it can equal no
// text; it is compared as hex.
func TestNonUTF8TextStaysBytes(t *testing.T) {
	got, err := ObservedOfOutput(Output{Kind: EncText, Data: []byte{0xff, 0xfe, 'a'}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Encoding != EncHex || got.Output != "fffe61" {
		t.Errorf("observed %s %v, want hex fffe61", got.Encoding, got.Output)
	}
	if d := CompareObserved(textOut("\ufffd\ufffda"), got); len(d) == 0 {
		t.Error("invalid UTF-8 equals its replacement text")
	}
}
