package sqlite

import (
	"strings"
	"testing"
	"time"

	"nmb/internal/store"
)

func TestOONIDDLInSchema(t *testing.T) {
	if !strings.Contains(schemaSQL, ooniMeasurementDDL) {
		t.Fatal("ooniMeasurementDDL differs from schema.sql")
	}
}

// A version-3 file gets ooni_measurement and one history row 3 -> 4, once.
func TestMigrateV4(t *testing.T) {
	b := newBed(t)
	_ = b.open(t).Close()
	if err := b.raw(t).Exec("DROP TABLE ooni_measurement; UPDATE schema_history SET to_version = 3; PRAGMA user_version=3"); err != nil {
		t.Fatal(err)
	}
	for round := range 2 {
		s := b.open(t)
		c := b.raw(t)
		if n := selInt(t, c, "SELECT count(*) FROM schema_history WHERE from_version = 3 AND to_version = 4"); n != 1 {
			t.Fatalf("round %d: %d history rows", round, n)
		}
		if n := selInt(t, c, "SELECT count(*) FROM sqlite_schema WHERE name IN ('ooni_measurement', 'ooni_measurement_ts')"); n != 2 {
			t.Fatalf("round %d: table and index %d", round, n)
		}
		_ = s.Close()
		if err := c.Exec("PRAGMA user_version=3"); err != nil {
			t.Fatal(err)
		}
	}
}

func ooniRow(seq int64, at time.Time) OONIMeasurement {
	return OONIMeasurement{Seq: seq, TS: at, Test: "web_connectivity", Input: store.Some("https://www.example.test/"),
		Outcome: "anomaly", Category: store.Some("dns"), ASN: store.Some("AS3320"), CC: store.Some("DE")}
}

func TestOONIMeasurementsChecked(t *testing.T) {
	s := newBed(t).open(t)
	const run = "20261203T100000Z"
	ok := ooniRow(0, t0)
	bad := map[string]OONIMeasurement{
		"seq":      {Seq: -1, TS: t0, Test: "ndt", Outcome: "ok"},
		"test":     {Seq: 1, TS: t0, Test: "Web Conn", Outcome: "ok"},
		"outcome":  {Seq: 1, TS: t0, Test: "ndt", Outcome: "blocked"},
		"category": {Seq: 1, TS: t0, Test: "ndt", Outcome: "anomaly", Category: store.Some("<b>")},
		"asn":      {Seq: 1, TS: t0, Test: "ndt", Outcome: "ok", ASN: store.Some("3320")},
		"input":    {Seq: 1, TS: t0, Test: "ndt", Outcome: "ok", Input: store.Some("a\nb")},
		"long":     {Seq: 1, TS: t0, Test: "ndt", Outcome: "ok", Input: store.Some(strings.Repeat("a", ooniInputMax+1))},
	}
	for name, x := range bad {
		if err := s.AddOONIMeasurements(t.Context(), run, []OONIMeasurement{ok, x}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := s.AddOONIMeasurements(t.Context(), "../x", []OONIMeasurement{ok}); err == nil {
		t.Error("run id accepted")
	}
	if _, err := s.OONIMeasurements(t.Context(), "x' OR 1=1", 10); err == nil {
		t.Error("read with a bad run id")
	}
	for range 2 { // filling again adds nothing
		if err := s.AddOONIMeasurements(t.Context(), run, []OONIMeasurement{ok, ooniRow(1, t0.Add(time.Second))}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.OONIMeasurements(t.Context(), run, 10)
	if err != nil || len(rows) != 2 || rows[0] != ok {
		t.Fatalf("rows %+v %v", rows, err)
	}
}

// The prune keeps a measurement OONIDays and deletes it after.
func TestOONIMeasurementsKept90Days(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	old, recent := "20260801T100000Z", "20261101T100000Z"
	if err := s.AddOONIMeasurements(t.Context(), old, []OONIMeasurement{ooniRow(0, t0.AddDate(0, 0, -OONIDays-1))}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddOONIMeasurements(t.Context(), recent, []OONIMeasurement{ooniRow(0, t0.AddDate(0, 0, -OONIDays+1))}); err != nil {
		t.Fatal(err)
	}
	b.synced.Store(true)
	_, _ = s.Prune(t.Context(), t0, true)
	b.clk.Advance(PruneEvery)
	if _, err := s.Prune(t.Context(), t0, true); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.OONIMeasurements(t.Context(), old, 10); len(rows) != 0 {
		t.Fatal("old run kept")
	}
	if rows, _ := s.OONIMeasurements(t.Context(), recent, 10); len(rows) != 1 {
		t.Fatal("recent run deleted")
	}
}
