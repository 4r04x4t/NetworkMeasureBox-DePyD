package logclient

import (
	"encoding/json"
	"testing"
	"time"

	obslog "nmb/internal/obs/log"
)

// FuzzToCompat: records of other processes are untrusted input: no panic, and an accepted one
// keeps its cursor.
func FuzzToCompat(f *testing.F) {
	f.Add([]byte(`{"time":"2026-11-12T10:00:00.123Z","level":"info","comp":"netd","event":"e","msg":"","boot":"00000001","pid":1,"seq":2,"src":"a/b.go:1"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		recs := records("x", obslog.Page{Records: []json.RawMessage{raw}})
		for _, r := range recs {
			c, err := ToCompat(r, 1, time.UTC)
			if err != nil {
				continue
			}
			if c.Cursor.Seq != c.Seq || c.Logger == "" || c.LevelNo == 0 {
				t.Fatalf("%+v", c)
			}
		}
	})
}
