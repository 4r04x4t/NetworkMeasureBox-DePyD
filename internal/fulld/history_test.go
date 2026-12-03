package fulld

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/probe/outage"
	"nmb/internal/probe/result"
	"nmb/internal/speedstore"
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

// An outage the engine opens and closes is one stored row with its end and duration; a row left
// open by a run before is found again and closed, never stored twice.
func TestHistoryOutages(t *testing.T) {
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
	targets := []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	row := outage.Row{StartTS: t0.UnixMilli(), Cause: outage.CauseAllLost}
	h, _ := NewHistory(t.Context(), st, clk, targets)
	h.Outage(outage.Event{Kind: outage.Opened, Row: row})
	h.Close(time.Minute)
	h2, err := NewHistory(t.Context(), st, clk, targets) // a restart: the engine resumes the row
	if err != nil {
		t.Fatal(err)
	}
	h2.Outage(outage.Event{Kind: outage.Resumed, Row: row})
	row.EndTS, row.DurationMs, row.DurationSrc = row.StartTS+90_000, 90_000, outage.SrcMono
	h2.Outage(outage.Event{Kind: outage.Closed, Row: row})
	h2.Close(time.Minute)
	p, err := st.Outages(t.Context(), t0.Add(-time.Hour), t0.Add(time.Hour), "", 10)
	if err != nil || len(p.Rows) != 1 {
		t.Fatalf("%d rows %v", len(p.Rows), err)
	}
	o := p.Rows[0]
	if d, ok := o.DurationMS.Get(); !ok || d != 90_000 || !o.End.Set() || o.CauseCode.Or("") != outage.CauseAllLost {
		t.Fatalf("row %+v", o)
	}
}

// A speed-test row the result store accepted reaches the history with its values; an absent
// value stays absent.
func TestHistorySpeedRow(t *testing.T) {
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
	h, _ := NewHistory(t.Context(), st, clk, nil)
	down, ping, gate := int64(94_000_000), int64(12_500), int64(1)
	h.Speed(speedstore.Row{ID: 7, TS: t0.UnixMilli(), Trigger: "manual", Status: "ok", Engine: "librespeed",
		DownBps: &down, PingUs: &ping, GateVisible: &gate})
	h.Close(time.Minute)
	rows, err := st.SpeedtestsSince(t.Context(), 0, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("%d rows %v", len(rows), err)
	}
	r := rows[0]
	if r.DownBps.Or(0) != down || r.PingUs.Or(0) != ping || r.UpBps.Set() || !r.GateVisible.Or(false) || r.Engine != "librespeed" {
		t.Fatalf("row %+v", r)
	}
}
