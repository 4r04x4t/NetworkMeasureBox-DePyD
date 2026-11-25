package outage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// The vectors of spec/vectors/probe/outage-decide.json (brief M-02a section 3; M-02 6.4; the
// classification's are in the package account): scripted streams with the answer of this package, and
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

// playVector runs a vector's stream and gives the events as the vector files write them.
func playVector(t *testing.T, in decideIn) []decideEvent {
	roles := make([]Role, len(in.Roles))
	for i, r := range in.Roles {
		if roles[i] = Public; r == "gateway" {
			roles[i] = Gateway
		}
	}
	b := newBed(t, time.Duration(in.IntervalMs)*time.Millisecond, time.Duration(in.ThresholdMs)*time.Millisecond, roles...)
	b.play(in.Ticks...)
	b.idle(echoTimeout)
	got := []decideEvent{}
	for _, s := range b.events {
		row := s.ev.Row
		e := decideEvent{Kind: "open", StartMs: rel(row.StartTS), Cause: row.Cause}
		if s.ev.Kind == Closed {
			e = decideEvent{Kind: "close", StartMs: rel(row.StartTS), EndMs: rel(row.EndTS), DurationMs: row.DurationMs}
		}
		got = append(got, e)
	}
	return got
}

// agreesWithPython: Python recorded as many outages as were opened, each with the same cause,
// and none before its start here.
func agreesWithPython(t *testing.T, id string, got []decideEvent, want decideOut) bool {
	var opens []decideEvent
	for _, e := range got {
		if e.Kind == "open" {
			opens = append(opens, e)
		}
	}
	if len(opens) != len(want.Python) {
		return false
	}
	for i, o := range opens {
		if want.Python[i].OpenMs < o.StartMs {
			t.Errorf("%s: Python noticed outage %d at %d ms, before its start %d", id, i, want.Python[i].OpenMs, o.StartMs)
		}
		if want.Python[i].Cause != pythonCause(o.Cause) {
			return false
		}
	}
	return true
}

func TestDecideVectors(t *testing.T) {
	vf := readVectors[decideIn, decideOut](t, "outage-decide.json", "outage_decide")
	for _, v := range vf.Vectors {
		got, want := playVector(t, v.Input), v.Expect.Output
		if !slices.Equal(got, want.Events) {
			t.Errorf("%s: events %+v, want %+v", v.ID, got, want.Events)
			continue
		}
		agrees := agreesWithPython(t, v.ID, got, want)
		switch v.Prov.Python {
		case "same":
			if !agrees {
				t.Errorf("%s: marked same, but Python recorded %+v and this package %+v", v.ID, want.Python, got)
			}
		case "python_wrong":
			if agrees {
				t.Errorf("%s: marked python_wrong, but both record %+v", v.ID, got)
			}
		default:
			t.Errorf("%s: verdict %q", v.ID, v.Prov.Python)
		}
	}
}
