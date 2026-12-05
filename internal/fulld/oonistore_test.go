//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/ooni"
	"nmb/internal/store/sqlite"
	fake "nmb/internal/testbed/clock"
)

// A run's measurements go into the history store and come back as the page shows them; a run
// started more than 90 days ago is not stored.
func TestOONIStoreFill(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clk := fake.New(t0, nil)
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(sqlite.Options{Dir: dir, Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	o := ooniStore{db: st, clk: clk}
	ms := []ooni.Measurement{{Test: "web_connectivity", Input: "https://example.com/", Start: t0.Add(-time.Hour),
		Outcome: ooni.OutcomeAnomaly, Category: "dns", ASN: "AS3320", CC: "DE"}, {Test: "ndt", Start: t0, Outcome: ooni.OutcomeOK}}
	if _, ok, err := o.Measurements(t.Context(), "20261203T090000Z"); ok || err != nil {
		t.Fatalf("empty store: %v %v", ok, err)
	}
	if err := o.Fill(t.Context(), ooni.Run{ID: "20261203T090000Z"}, ms); err != nil {
		t.Fatal(err)
	}
	got, ok, err := o.Measurements(t.Context(), "20261203T090000Z")
	if err != nil || !ok || len(got) != 2 || got[0] != ms[0] || got[1] != ms[1] {
		t.Fatalf("%+v %v %v", got, ok, err)
	}
	old := ooni.Run{ID: t0.AddDate(0, 0, -91).Format("20060102T150405Z")}
	if err := o.Fill(t.Context(), old, ms); err == nil {
		t.Fatal("a run past 90 days stored")
	}
	if err := o.Fill(t.Context(), ooni.Run{ID: "../../x"}, ms); err == nil {
		t.Fatal("a bad run id stored")
	}
}
