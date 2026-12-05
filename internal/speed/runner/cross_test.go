//go:build !router

package runner

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/cross"
)

// runCross runs one person's test of 5 s on the fake clock with the link counter moving delta
// bytes, and returns the figure stored in its row.
func runCross(t *testing.T, delta uint64, readErr bool) *cross.Figure {
	t.Helper()
	f := newFixture(t)
	f.links.seq = []uint64{1000, 1000 + delta}
	f.links.readErr = readErr
	f.eng.set(func(context.Context, speed.Request) speed.Result {
		f.clk.Advance(5 * time.Second)
		return okResult()
	})
	f.person()
	var raw struct {
		Cross *cross.Figure `json:"cross_traffic"`
	}
	if err := json.Unmarshal([]byte(str(f.rows()[0].RawJSON)), &raw); err != nil {
		t.Fatalf("raw_json: %v", err)
	}
	return raw.Cross
}

// G7a: the other traffic during a run is stored with the row; a busy line is flagged.
func TestCrossTrafficDisturbed(t *testing.T) {
	c := runCross(t, 20_000_000, false) // engine 1.5 MB, counter 20 MB in 5 s
	if c == nil || c.OtherBytes != 18_500_000 || c.OtherBps != 29_600_000 || !c.Disturbed {
		t.Fatalf("cross %+v", c)
	}
}

// G7a: protocol overhead alone is not other traffic for the verdict.
func TestCrossTrafficQuiet(t *testing.T) {
	c := runCross(t, 1_600_000, false)
	if c == nil || c.OtherBytes != 100_000 || c.Disturbed {
		t.Fatalf("cross %+v", c)
	}
}

// G7a: an unreadable counter stores no figure (never a zero).
func TestCrossTrafficUnreadableIsAbsent(t *testing.T) {
	if c := runCross(t, 20_000_000, true); c != nil {
		t.Fatalf("cross %+v", c)
	}
}
