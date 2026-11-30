package logclient

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

type vectorFile struct {
	Area    string `json:"area"`
	Op      string `json:"op"`
	Vectors []struct {
		ID     string          `json:"id"`
		Input  json.RawMessage `json:"input"`
		Expect json.RawMessage `json:"expect"`
	} `json:"vectors"`
}

func loadVectors(t *testing.T, name, op string) vectorFile {
	t.Helper()
	raw, err := os.ReadFile("../../../spec/vectors/log/" + name) // #nosec G304 -- a vector file of spec/vectors/log
	if err != nil {
		t.Fatal(err)
	}
	var f vectorFile
	if err := json.Unmarshal(raw, &f); err != nil || f.Area != "log" || f.Op != op || len(f.Vectors) == 0 {
		t.Fatalf("%s: %v", name, err)
	}
	for i, v := range f.Vectors {
		var e struct {
			Output json.RawMessage `json:"output"`
		}
		if err := json.Unmarshal(v.Expect, &e); err != nil || len(e.Output) == 0 {
			t.Fatalf("%s %s: no expect.output (%v)", name, v.ID, err)
		}
		f.Vectors[i].Expect = e.Output // F-07 4.1: the expected answer is expect.output
	}
	return f
}

// T-C03-07 (T-LOG-10; REQ-RE-0331, REQ-RM-1197): the compatibility record has Python's fields
// of /api/dev/logs in Python's order with the native fields beside them, ts_iso with the offset.
func TestCompatRecordVectors(t *testing.T) {
	for _, v := range loadVectors(t, "compat-record.json", "compat_record").Vectors {
		var in struct {
			ID     int64  `json:"id"`
			Offset int    `json:"zone_offset_s"`
			Line   string `json:"line"`
		}
		var want struct {
			Record     json.RawMessage `json:"record"`
			PythonKeys []string        `json:"python_keys"`
		}
		if json.Unmarshal(v.Input, &in) != nil || json.Unmarshal(v.Expect, &want) != nil {
			t.Fatalf("%s: bad vector", v.ID)
		}
		c, err := ToCompat(Record{Raw: json.RawMessage(in.Line)}, in.ID, time.FixedZone("", in.Offset))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := json.Marshal(c)
		var a, b any
		_ = json.Unmarshal(got, &a)
		_ = json.Unmarshal(want.Record, &b)
		ga, _ := json.Marshal(a)
		gb, _ := json.Marshal(b)
		if !bytes.Equal(ga, gb) {
			t.Errorf("%s:\n got %s\nwant %s", v.ID, ga, gb)
		}
		for i, k := range want.PythonKeys { // Python's order first
			if idx := bytes.Index(got, []byte(`"`+k+`":`)); idx < 0 || i > 0 && idx < bytes.Index(got, []byte(`"`+want.PythonKeys[i-1]+`":`)) {
				t.Errorf("%s: key %s missing or out of Python's order in %s", v.ID, k, got)
			}
		}
	}
}

type compatStep struct {
	Merge   *map[string][]int `json:"merge"`
	Restart bool              `json:"restart_api"`
	Poll    *struct {
		Since *int64 `json:"since_id"`
		Epoch string `json:"epoch"`
		Limit int    `json:"limit"`
	} `json:"poll"`
	Expect struct {
		Messages []string `json:"messages"`
		IDs      []int64  `json:"ids"`
		LastID   int64    `json:"last_id"`
		Lost     bool     `json:"lost"`
	} `json:"expect"`
}

// T-C03-07: the vector log/compat-id-two-processes with an API restart.
func TestCompatIDVectors(t *testing.T) {
	for _, v := range loadVectors(t, "compat-id.json", "compat_id").Vectors {
		var in struct {
			A     []string     `json:"lines_a"`
			B     []string     `json:"lines_b"`
			Steps []compatStep `json:"steps"`
		}
		if err := json.Unmarshal(v.Input, &in); err != nil {
			t.Fatal(err)
		}
		sc := &scenario{lines: map[string][]string{"a": in.A, "b": in.B}, epoch: 1000}
		sc.m = NewIDMap(sc.epoch)
		for i, s := range in.Steps {
			sc.step(t, v.ID, i, s)
		}
	}
}

// scenario runs the steps of a compat-id vector: an API with its id map and its epochs.
type scenario struct {
	lines       map[string][]string
	epoch, prev int64
	m           *IDMap
}

func (sc *scenario) step(t *testing.T, id string, i int, s compatStep) {
	switch {
	case s.Merge != nil:
		var lists [][]Record
		for _, src := range []string{"a", "b"} {
			lists = append(lists, records(src, pageOf(sc.lines[src], (*s.Merge)[src])))
		}
		sc.m.Add(mergeLists(lists))
	case s.Restart:
		sc.prev, sc.epoch = sc.epoch, sc.epoch+1
		sc.m = NewIDMap(sc.epoch)
	case s.Poll != nil:
		e := sc.epoch
		if s.Poll.Epoch == "previous" {
			e = sc.prev
		}
		var n int64
		if s.Poll.Since != nil {
			n = *s.Poll.Since
		}
		checkAnswer(t, id, i, sc.m.Since(n, e, s.Poll.Since != nil, s.Poll.Limit, time.UTC), s)
	}
}

func checkAnswer(t *testing.T, id string, step int, a Answer, s compatStep) {
	t.Helper()
	var msgs []string
	var ids []int64
	for _, r := range a.Records {
		msgs, ids = append(msgs, r.Message), append(ids, r.ID)
	}
	gm, _ := json.Marshal(msgs)
	wm, _ := json.Marshal(s.Expect.Messages)
	gi, _ := json.Marshal(ids)
	wi, _ := json.Marshal(s.Expect.IDs)
	if (len(msgs) > 0 || len(s.Expect.Messages) > 0) && !bytes.Equal(gm, wm) || (len(ids) > 0 || len(s.Expect.IDs) > 0) && !bytes.Equal(gi, wi) ||
		a.LastID != s.Expect.LastID || a.Lost != s.Expect.Lost {
		t.Errorf("%s step %d: got %s %s last %d lost %v, want %+v", id, step, gm, gi, a.LastID, a.Lost, s.Expect)
	}
}
