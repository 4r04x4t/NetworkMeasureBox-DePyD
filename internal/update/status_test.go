//go:build !router

package update

import (
	"testing"
	"time"
)

func TestStatusSummary(t *testing.T) {
	ts := time.Date(2026, 12, 5, 15, 5, 0, 0, time.UTC).UnixMilli()
	for _, c := range []struct {
		st   Status
		want string
	}{
		{Status{State: StateFailed, Error: "no release key", TS: ts}, "idle (last attempt refused: no release key, 2026-12-05 15:05 UTC)"},
		{Status{State: StateFailed, Error: "signature does not verify", TS: ts}, "idle (last attempt failed: signature does not verify, 2026-12-05 15:05 UTC)"},
		{Status{State: StateRolledBack, Error: "x\ny"}, "idle (last attempt rolled back: x y)"},
		{Status{State: StateStaged}, "staged"},
		{Status{State: StateUpToDate, TS: ts}, "idle"},
		{Status{}, "idle"},
	} {
		if got := c.st.Summary(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.st, got, c.want)
		}
	}
}
