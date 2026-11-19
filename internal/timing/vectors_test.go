package timing_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/timing"
)

func TestMain(m *testing.M) { host.Main(m) }

// vectorFile is F-07's vector file form, with this package's inputs and outputs left raw.
type vectorFile struct {
	Area    string `json:"area"`
	Op      string `json:"op"`
	Vectors []struct {
		ID     string          `json:"id"`
		Input  json.RawMessage `json:"input"`
		Expect struct {
			Output json.RawMessage `json:"output"`
			Error  string          `json:"error"`
		} `json:"expect"`
	} `json:"vectors"`
}

func loadVectors(t *testing.T, name, op string) vectorFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "vectors", "clock", name)) // #nosec G304 -- a vector file
	if err != nil {
		t.Fatal(err)
	}
	var vf vectorFile
	if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "clock" || vf.Op != op || len(vf.Vectors) == 0 {
		t.Fatalf("%s: %v (area %q op %q)", name, err, vf.Area, vf.Op)
	}
	return vf
}

func decode(t *testing.T, id string, raw json.RawMessage, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("%s: %v", id, err)
	}
}

// T-C05-17: FormatRecord and ParseRecord vectors.
func TestRecordVectors(t *testing.T) {
	for _, v := range loadVectors(t, "record-format.json", "format_record").Vectors {
		var in struct{ Ms int64 }
		var out struct{ Text string }
		decode(t, v.ID, v.Input, &in)
		decode(t, v.ID, v.Expect.Output, &out)
		if got := timing.FormatRecord(in.Ms); got != out.Text {
			t.Errorf("%s: %q, want %q", v.ID, got, out.Text)
		}
	}
	for _, v := range loadVectors(t, "record-parse.json", "parse_record").Vectors {
		var in struct{ Text string }
		decode(t, v.ID, v.Input, &in)
		ms, err := timing.ParseRecord(in.Text)
		switch v.Expect.Error {
		case "":
			var out struct{ Ms int64 }
			decode(t, v.ID, v.Expect.Output, &out)
			if err != nil || ms != out.Ms {
				t.Errorf("%s: %d %v, want %d", v.ID, ms, err, out.Ms)
			}
		case "no_zone":
			if !errors.Is(err, timing.ErrNoZone) {
				t.Errorf("%s: err %v, want ErrNoZone", v.ID, err)
			}
		default:
			if err == nil || errors.Is(err, timing.ErrNoZone) {
				t.Errorf("%s: err %v, want a parse error", v.ID, err)
			}
		}
	}
}

type endVector struct {
	MonoMs        *int64 `json:"mono_ms"`
	Boot          string `json:"boot"`
	BootMs        int64  `json:"boot_ms"`
	WallMs        *int64 `json:"wall_ms"`
	Synced        bool   `json:"synced"`
	NoStepBetween bool   `json:"no_step_between"`
}

func (e endVector) span(origin clock.Mono) timing.Span {
	s := timing.Span{Synced: e.Synced, NoStepBetween: e.NoStepBetween}
	if e.MonoMs != nil {
		s.Mono = origin.Add(time.Duration(*e.MonoMs) * time.Millisecond)
	}
	if e.Boot != "" {
		s.Boot, s.BootKnown = clock.BootStamp{Boot: e.Boot, Ms: e.BootMs}, true
	}
	if e.WallMs != nil {
		s.Wall = time.UnixMilli(*e.WallMs).UTC()
	}
	return s
}

// T-C05-25: StoredDuration vectors.
func TestStoredDurationVectors(t *testing.T) {
	for _, v := range loadVectors(t, "stored-duration.json", "stored_duration").Vectors {
		var in struct{ Start, End endVector }
		var out struct {
			Ms     int64
			Source string
			Known  *bool
		}
		decode(t, v.ID, v.Input, &in)
		decode(t, v.ID, v.Expect.Output, &out)
		origin := newFake().Mono()
		ms, source, ok := timing.StoredDuration(in.Start.span(origin), in.End.span(origin))
		want := out.Known == nil || *out.Known
		if ok != want || ok && (ms != out.Ms || source != out.Source) {
			t.Errorf("%s: %d %q %v, want %d %q %v", v.ID, ms, source, ok, out.Ms, out.Source, want)
		}
	}
}

// T-C05-25: Monos of two sources are not one process run: the boot stamps decide.
func TestStoredDurationForeignMonos(t *testing.T) {
	a := timing.Span{Mono: newFake().Mono(), Boot: clock.BootStamp{Boot: "0123abcd", Ms: 1000}, BootKnown: true}
	b := timing.Span{Mono: newFake().Mono(), Boot: clock.BootStamp{Boot: "0123abcd", Ms: 4000}, BootKnown: true}
	if ms, src, ok := timing.StoredDuration(a, b); !ok || ms != 3000 || src != timing.SourceBoottime {
		t.Fatalf("%d %q %v", ms, src, ok)
	}
}

// T-C05-16: Age vectors.
func TestAgeVectors(t *testing.T) {
	for _, v := range loadVectors(t, "boot-age.json", "age").Vectors {
		var in struct{ Then, Now clock.BootStamp }
		var out struct {
			Ms    int64
			Known *bool
		}
		decode(t, v.ID, v.Input, &in)
		decode(t, v.ID, v.Expect.Output, &out)
		d, ok := clock.Age(in.Then, in.Now)
		want := out.Known == nil || *out.Known
		if ok != want || ok && d != time.Duration(out.Ms)*time.Millisecond {
			t.Errorf("%s: %v %v", v.ID, d, ok)
		}
	}
}
