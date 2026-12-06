package export

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// vector is one entry of a file under spec/vectors/export/.
type vector struct {
	ID     string
	Input  json.RawMessage
	Expect struct {
		Output json.RawMessage
		Error  string
	}
}

// loadVectors reads spec/vectors/export/<name>.json and checks its op and that it holds at
// least min vectors (an emptied file must not pass).
func loadVectors(t *testing.T, name, op string, min int) []vector {
	t.Helper()
	raw, err := fs.ReadFile(os.DirFS(filepath.Join("..", "..", "spec", "vectors", "export")), name+".json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Area, Op string
		Vectors  []vector
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Area != "export" || f.Op != op || len(f.Vectors) < min {
		t.Fatalf("%s: area %q op %q with %d vectors, want export/%s with at least %d", name, f.Area, f.Op, len(f.Vectors), op, min)
	}
	return f.Vectors
}

// decode reads a vector member strictly: a member the test does not know fails it.
func decode(t *testing.T, id string, raw json.RawMessage, into any) {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		t.Fatalf("%s: %v", id, err)
	}
}

// slicePager serves rows from memory in pages; its key is the count of rows served.
type slicePager[T any] struct {
	rows   []T
	calls  int
	limits []int
	before func(served int) // called at the start of every Next
}

func (p *slicePager[T]) Next(_ context.Context, after Key, limit int) ([]T, Key, error) {
	p.calls++
	p.limits = append(p.limits, limit)
	sign := int64(-1) // speed rows and events: newest first, so the key goes down
	if _, ping := any(p.rows).([]PingMinute); ping {
		sign = 1 // ping minutes: oldest first, the key goes up
	}
	start := 0
	if after.Valid {
		start = int(after.ID * sign)
	}
	if p.before != nil {
		p.before(start)
	}
	end := min(start+limit, len(p.rows))
	return p.rows[start:end], Key{ID: int64(end) * sign, Valid: true}, nil
}

func pagerOf[T any](rows ...T) *slicePager[T] { return &slicePager[T]{rows: rows} }

// lines splits CSV output at CRLF and fails when the output does not end with one.
func lines(t *testing.T, out string) []string {
	t.Helper()
	if !strings.HasSuffix(out, "\r\n") {
		t.Fatalf("output does not end with CRLF: %q", out)
	}
	return strings.Split(strings.TrimSuffix(out, "\r\n"), "\r\n")
}

func ptr[T any](v T) *T { return &v }

// pythonSetupCodes are the code lists of nmb/common/net_setup.py@7b7b05b:38-41, as a fake of
// C-11's lists.
func pythonSetupCodes(col SetupColumn, code string) bool {
	lists := map[SetupColumn][]string{
		SetupMode:    {"standalone", "mode_a", "mode_b"},
		SetupUplink:  {"ethernet", "pppoe", "wifi", "usb", "bridge", "passthrough", "lag"},
		SetupISPPath: {"direct_pppoe", "direct_public", "direct_cgnat", "behind_router"},
		SetupSource:  {"recorded", "changed", "derived"},
	}
	for _, c := range lists[col] {
		if c == code {
			return true
		}
	}
	return false
}

// The local time columns are written in UTC in the tests (the vectors are zone-free).
func init() { UseZone(Zone{Loc: time.UTC, Name: "UTC"}) }
