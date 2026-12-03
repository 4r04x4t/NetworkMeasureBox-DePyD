package fulld

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/probe/result"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
	fakeclock "nmb/internal/testbed/clock"
)

// The probe's outcomes reach the store as raw samples: answered with its RTT in µs, lost
// without one, not-measured not at all; the store computes the minute.
func TestHistorySamplesIntoStore(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clk := fakeclock.New(t0, nil)
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(sqlite.Options{Dir: dir, Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	targets := []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")}
	h, err := NewHistory(t.Context(), st, clk, targets)
	if err != nil {
		t.Fatal(err)
	}
	ms := t0.UnixMilli()
	h.RTT(0, ms, 1500*time.Microsecond)
	h.Sample(result.Result{Target: 0, Outcome: result.Answered, TxWallMs: ms})
	h.Sample(result.Result{Target: 0, Outcome: result.LostTimeout, TxWallMs: ms + 500})
	h.Sample(result.Result{Target: 1, Outcome: result.NotMeasured, TxWallMs: ms})
	h.Sample(result.Result{Target: 7, Outcome: result.Answered, TxWallMs: ms})
	h.Close(time.Minute)
	p, err := st.Samples(t.Context(), store.None[int64](), t0, t0.Add(time.Minute), "", 10)
	if err != nil || len(p.Rows) != 2 {
		t.Fatalf("stored %d samples, %v", len(p.Rows), err)
	}
	if v, ok := p.Rows[0].RTTus.Get(); !ok || v != 1500 || p.Rows[1].RTTus.Set() {
		t.Fatalf("rows %+v", p.Rows)
	}
	if n, _ := st.Rollup(t.Context(), t0.Add(2*time.Minute)); n != 1 {
		t.Fatalf("rolled %d minutes", n)
	}
}
