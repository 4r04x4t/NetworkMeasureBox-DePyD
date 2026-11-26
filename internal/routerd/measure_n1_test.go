package routerd

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// checkNoRowWithoutSamples is the second half of TestDaemonNotMeasuring (M-01 micro-round N1).
func (b *probeBed) checkNoRowWithoutSamples() {
	b.t.Helper()
	// N1 (brief 3.6.2, REQ-CL-0152): the minutes without samples finish, but have no row: no
	// minute file, no probe_<n>, no probe_minute; their gaps are in probe_<n>_why and the totals
	b.advance(70*time.Second, 250*time.Millisecond)
	b.eventually("a minute without samples finished", func() bool {
		snap := b.e.Stats().Snapshot()
		return snap.Targets[0].HasLast && snap.Targets[1].HasLast
	})
	// the record is renewed every third tick: until it shows the finished minute, one more tick
	// (DIAG-1: read at once, it was now and then the record of before, on a loaded machine)
	var d map[string]any
	b.eventually("the record shows the finished minute", func() bool {
		if d = b.record().details(); d["probe_1_why"] != nil {
			return true
		}
		b.advance(TickPeriod, 250*time.Millisecond)
		return false
	})
	if why, _ := d["probe_1_why"].(string); !strings.Contains(why, "not_measured ") || strings.Contains(why, "not_measured 0") ||
		d["probe_1"] != nil || d["probe_minute"] != nil || d["probe_minutes"] != float64(0) || d["probe_not_measured"] == float64(0) {
		b.t.Fatalf("details after a minute without samples %v", d)
	}
	if _, err := os.Stat(filepath.Join(b.dir, ramFileName)); !os.IsNotExist(err) {
		b.t.Fatalf("a minute file without samples: %v", err)
	}
}
