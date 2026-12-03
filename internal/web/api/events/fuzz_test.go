//go:build !router

package events_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// FuzzS02c_Query: any query through S-01g's parser and the area's checks answers 200 or 400,
// never 5xx or a panic, and a 200 is a well-formed page newest first.
func FuzzS02c_Query(f *testing.F) {
	for _, s := range []string{"", "limit=1", "severity=crit&kind=outage_start", "from=2026-12-03&to=1780000000000",
		"cursor=djEuMC4z", "cursor=djIuMC4z", "from=2026-12-03T10:00:00%2B01:00", "limit=500&source=probe", "%ff=1"} {
		f.Add(s)
	}
	b := newBed(f)
	for i := range 20 {
		b.out.close(baseTS+int64(i)*60_000, "all_targets_lost")
	}
	b.out.openOne(baseTS + 3_600_000)
	f.Fuzz(func(t *testing.T, q string) {
		b.t = t
		a := b.get("/api/events?" + q)
		switch a.status {
		case http.StatusBadRequest:
			return
		case http.StatusOK:
		default:
			if a.status >= 500 {
				t.Fatalf("%q: %d %s", q, a.status, a.body)
			}
			return
		}
		var l listAnswer
		if err := json.Unmarshal(a.body, &l); err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		for i := 1; i < len(l.Events); i++ {
			if l.Events[i].ID >= l.Events[i-1].ID {
				t.Fatalf("%q: not newest first", q)
			}
		}
	})
}
