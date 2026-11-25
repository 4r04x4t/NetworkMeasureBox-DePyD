package account

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/ownaction/spans"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// T-M02-51 .. -53 (M02A-R13, REQ-CL-0189, REQ-CL-0165, REQ-CL-0132, KF-0031, KF-0106): an
// outage against the box's own windows; the cases of tests/test_own_outages.py@ad3758c:50-76
// and tests/test_review_fixes.py@ad3758c:127-146.
func TestClassify(t *testing.T) {
	const s = 1000
	// one own window of 60 s with its grace: 5 s before, 120 s after
	own := []spans.Span{{Start: 1000*s - 5*s, End: 1060*s + 120*s}}
	for name, c := range map[string]struct {
		start, end int64
		windows    []spans.Span
		want       Class
	}{
		"no window: all of it is the line's":           {0, 300 * s, nil, Class{LineMs: 300 * s}},
		"inside the window and its grace: own":         {1010 * s, 1100 * s, own, Class{Own: true, OwnMs: 90 * s}},
		"10 minutes over a 60 s window: 415 s counted": {1000 * s, 1600 * s, own, Class{LineMs: 420 * s, OwnMs: 180 * s}},
		"began 40 s before the window: the line's":     {955 * s, 1100 * s, own, Class{LineMs: 40 * s, OwnMs: 105 * s}},
		"began in the window, 29.999 s left: own":      {1100 * s, 1180*s + 29_999, own, Class{Own: true, OwnMs: 80*s + 29_999}},
		"began in the window, 30 s left: the line's":   {1100 * s, 1210 * s, own, Class{LineMs: 30 * s, OwnMs: 80 * s}},
		"began at the window's last ms: in it":         {1180 * s, 1200 * s, own, Class{LineMs: 20 * s}},
		"end before start":                             {5, 4, own, Class{}},
	} {
		if got := Classify(c.start, c.end, c.windows); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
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

// The vectors of spec/vectors/probe/outage-classify.json: outages against own windows with
// this package's answer and, beside it, what metrics.py@ad3758c:340-358 answered on the same input
// (captured with the script of docs/briefs/M-02a-notes.md section 4); all of them agree.
func TestClassifyVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "spec", "vectors", "probe", "outage-classify.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vf struct {
		Area, Op string
		Vectors  []struct {
			ID     string
			Input  classifyIn
			Expect struct{ Output classifyOut }
			Prov   struct{ Python string } `json:"provenance"`
		}
	}
	if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "probe" || vf.Op != "outage_classify" || len(vf.Vectors) < 8 {
		t.Fatalf("vector file: %v", err)
	}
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
