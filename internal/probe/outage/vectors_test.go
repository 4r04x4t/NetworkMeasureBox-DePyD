package outage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/ownaction/spans"
)

// The vectors of spec/vectors/probe/outage-decide.json and outage-classify.json (brief M-02a
// section 3; M-02 6.4): scripted streams and outages with the answer of this package, and
// beside it what the Python reference's own code answered on the same input (captured with
// docs/briefs/M-02a-notes.md section 4's script, python3 -I). A vector marked "same" must agree
// with Python in what it decides (how many outages, which cause; own or the line's, and the
// seconds); Python stamps an outage when it notices it, so its times are never before these
// (M02-F1). A vector marked "python_wrong" must differ, and says why.

type vectorFile[I, O any] struct {
	Area, Op string
	Vectors  []struct {
		ID     string
		Input  I
		Expect struct{ Output O }
		Prov   struct{ Python string } `json:"provenance"`
	}
}

func readVectors[I, O any](t *testing.T, name, op string) vectorFile[I, O] {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "vectors", "probe", name))
	if err != nil {
		t.Fatal(err)
	}
	var vf vectorFile[I, O]
	if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "probe" || vf.Op != op || len(vf.Vectors) < 8 {
		t.Fatalf("vector file %s: %v", name, err)
	}
	return vf
}

type decideIn struct {
	Roles       []string
	IntervalMs  int64 `json:"interval_ms"`
	ThresholdMs int64 `json:"threshold_ms"`
	Ticks       []string
}

type decideEvent struct {
	Kind       string `json:"kind"`
	StartMs    int64  `json:"start_ms"`
	Cause      string `json:"cause,omitempty"`
	EndMs      int64  `json:"end_ms,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
}

type decideOut struct {
	Events []decideEvent
	Python []struct {
		OpenMs  int64 `json:"open_ms"`
		CloseMs int64 `json:"close_ms"`
		Cause   string
	}
}

// pythonCause is Python's cause text for a code (engine.py@ad3758c:340-346).
func pythonCause(code string) string {
	if code == CauseGatewayAnswers {
		return "internet targets unreachable while the local gateway answers"
	}
	return "all probe targets unreachable"
}

func TestDecideVectors(t *testing.T) {
	vf := readVectors[decideIn, decideOut](t, "outage-decide.json", "outage_decide")
	for _, v := range vf.Vectors {
		roles := make([]Role, len(v.Input.Roles))
		for i, r := range v.Input.Roles {
			if roles[i] = Public; r == "gateway" {
				roles[i] = Gateway
			}
		}
		b := newBed(t, time.Duration(v.Input.IntervalMs)*time.Millisecond, time.Duration(v.Input.ThresholdMs)*time.Millisecond, roles...)
		b.play(v.Input.Ticks...)
		b.idle(echoTimeout)
		var got []decideEvent
		for _, s := range b.events {
			row := s.ev.Row
			e := decideEvent{Kind: "open", StartMs: rel(row.StartTS), Cause: row.Cause}
			if s.ev.Kind == Closed {
				e = decideEvent{Kind: "close", StartMs: rel(row.StartTS), EndMs: rel(row.EndTS), DurationMs: row.DurationMs}
			}
			got = append(got, e)
		}
		want := v.Expect.Output
		if len(got) != len(want.Events) {
			t.Errorf("%s: events %+v, want %+v", v.ID, got, want.Events)
			continue
		}
		var opens []decideEvent
		for i, e := range got {
			if e != want.Events[i] {
				t.Errorf("%s: event %d is %+v, want %+v", v.ID, i, e, want.Events[i])
			}
			if e.Kind == "open" {
				opens = append(opens, e)
			}
		}
		agrees := len(opens) == len(want.Python)
		for i := 0; agrees && i < len(opens); i++ {
			agrees = want.Python[i].Cause == pythonCause(opens[i].Cause)
			if want.Python[i].OpenMs < opens[i].StartMs {
				t.Errorf("%s: Python noticed outage %d at %d ms, before its start %d", v.ID, i, want.Python[i].OpenMs, opens[i].StartMs)
			}
		}
		switch v.Prov.Python {
		case "same":
			if !agrees {
				t.Errorf("%s: marked same, but Python recorded %+v and this package %+v", v.ID, want.Python, opens)
			}
		case "python_wrong":
			if agrees {
				t.Errorf("%s: marked python_wrong, but both record %+v", v.ID, opens)
			}
		default:
			t.Errorf("%s: verdict %q", v.ID, v.Prov.Python)
		}
	}
}

type classifyIn struct {
	Start, End int64
	Windows    [][2]int64
}

type classifyOut struct {
	Own    bool
	LineMs int64 `json:"line_ms"`
	OwnMs  int64 `json:"own_ms"`
	Python struct {
		Kind        string
		DurationSec int64 `json:"duration_sec"`
		OwnSec      int64 `json:"own_sec"`
	}
}

func TestClassifyVectors(t *testing.T) {
	vf := readVectors[classifyIn, classifyOut](t, "outage-classify.json", "outage_classify")
	for _, v := range vf.Vectors {
		var windows []spans.Span
		for _, w := range v.Input.Windows {
			windows = append(windows, spans.Span{Start: w[0], End: w[1]})
		}
		got, want := Classify(v.Input.Start, v.Input.End, windows), v.Expect.Output
		if got != (Class{Own: want.Own, LineMs: want.LineMs, OwnMs: want.OwnMs}) {
			t.Errorf("%s: %+v, want %+v", v.ID, got, want)
		}
		py := want.Python
		if v.Prov.Python != "same" || (py.Kind == "own") != got.Own || py.DurationSec != got.LineMs/1000 || py.OwnSec != got.OwnMs/1000 {
			t.Errorf("%s: Python answered %+v (verdict %s), this package %+v", v.ID, py, v.Prov.Python, got)
		}
	}
}

// printDecide prints what this package answers on the cases of NMB_M02A_CASES (the generator of
// the vector files, notes section 4); without the variable it does nothing.
func TestPrintVectorAnswers(t *testing.T) {
	path := os.Getenv("NMB_M02A_CASES")
	if path == "" {
		t.Skip("NMB_M02A_CASES is not set")
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- the developer's own file
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Decide []struct {
			Name string
			decideIn
		}
		Classify []struct {
			Name string
			classifyIn
		}
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	for _, c := range cases.Decide {
		roles := make([]Role, len(c.Roles))
		for i, r := range c.Roles {
			if roles[i] = Public; r == "gateway" {
				roles[i] = Gateway
			}
		}
		b := newBed(t, time.Duration(c.IntervalMs)*time.Millisecond, time.Duration(c.ThresholdMs)*time.Millisecond, roles...)
		b.play(c.Ticks...)
		b.idle(echoTimeout)
		events := []decideEvent{}
		for _, s := range b.events {
			row := s.ev.Row
			e := decideEvent{Kind: "open", StartMs: rel(row.StartTS), Cause: row.Cause}
			if s.ev.Kind == Closed {
				e = decideEvent{Kind: "close", StartMs: rel(row.StartTS), EndMs: rel(row.EndTS), DurationMs: row.DurationMs}
			}
			events = append(events, e)
		}
		out[c.Name] = events
	}
	for _, c := range cases.Classify {
		var windows []spans.Span
		for _, w := range c.Windows {
			windows = append(windows, spans.Span{Start: w[0], End: w[1]})
		}
		got := Classify(c.Start, c.End, windows)
		out[c.Name] = map[string]any{"own": got.Own, "line_ms": got.LineMs, "own_ms": got.OwnMs}
	}
	text, _ := json.MarshalIndent(out, "", " ")
	t.Logf("NMB-M02A-ANSWERS\n%s", text)
}
