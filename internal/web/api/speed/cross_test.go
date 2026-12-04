//go:build !router

package speed

import (
	"encoding/json"
	"testing"

	"nmb/internal/speedstore"
)

// G7a: a row's other traffic is served as three plain members; a row without it, or with a
// malformed one, has none, and the rest of raw_json stays hidden.
func TestG7a_CrossTrafficServed(t *testing.T) {
	raw := `{"secret":"x","cross_traffic":{"other_bytes":5,"other_bps":40,"disturbed":true}}`
	bad := `{"cross_traffic":{"other_bytes":5}}`
	for _, c := range []struct {
		raw  *string
		want bool
	}{{&raw, true}, {&bad, false}, {nil, false}} {
		var m map[string]any
		if err := json.Unmarshal(publicRow(&speedstore.Row{ID: 1, RawJSON: c.raw}), &m); err != nil {
			t.Fatal(err)
		}
		_, has := m["cross_disturbed"]
		if has != c.want || m["secret"] != nil || m["raw_json"] != nil {
			t.Fatalf("row %v", m)
		}
		if c.want && (m["cross_other_bytes"] != 5.0 || m["cross_other_bps"] != 40.0 || m["cross_disturbed"] != true) {
			t.Fatalf("row %v", m)
		}
	}
}
