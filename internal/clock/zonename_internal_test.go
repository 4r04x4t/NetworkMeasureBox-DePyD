package clock

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// T-C05-23: the zone-name vectors of spec/vectors/clock/zone-name.json (O-F04-437).
func TestZoneNameVectors(t *testing.T) {
	var vf struct {
		Area, Op string
		Vectors  []struct {
			ID     string
			Input  struct{ Name string }
			Expect struct{ Output struct{ Valid bool } }
		}
	}
	raw := mustRead(t, filepath.Join("..", "..", "spec", "vectors", "clock", "zone-name.json"))
	if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "clock" || vf.Op != "zone_name" || len(vf.Vectors) < 10 {
		t.Fatalf("vector file: %v", err)
	}
	for _, v := range vf.Vectors {
		if got := validZoneName(v.Input.Name); got != v.Expect.Output.Valid {
			t.Errorf("%s %q: valid %v, want %v", v.ID, v.Input.Name, got, v.Expect.Output.Valid)
		}
	}
}
