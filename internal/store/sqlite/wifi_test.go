package sqlite

import (
	"strings"
	"testing"
	"time"

	"nmb/internal/store"
)

// The migration's DDL is schema.sql's text, so a migrated file equals a new one.
func TestWifiDDLInSchema(t *testing.T) {
	if !strings.Contains(schemaSQL, wifiSampleDDL) {
		t.Fatal("wifiSampleDDL differs from schema.sql")
	}
}

// toV2 turns a new file back into what a version-2 build left: no wifi_sample, user_version 2,
// only the creation row (to_version 2) in schema_history.
func toV2(t *testing.T, b *bed) {
	t.Helper()
	c := b.raw(t)
	if err := c.Exec("DROP TABLE wifi_sample; DROP TABLE ooni_measurement; UPDATE schema_history SET to_version = 2; PRAGMA user_version=2"); err != nil {
		t.Fatal(err)
	}
}

// A version-2 file is migrated once: the table, one history row 2 -> 3 and user_version 3. A
// second open, and an older build that set user_version back to 2, add nothing.
func TestMigrateV3Idempotent(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	_ = s.Close()
	toV2(t, b)
	for round := range 3 {
		s = b.open(t)
		c := b.raw(t)
		if v := queryInt(t, c, "user_version"); v != SchemaVersion {
			t.Fatalf("round %d: user_version %d", round, v)
		}
		if n := selInt(t, c, "SELECT count(*) FROM schema_history WHERE from_version = 2 AND to_version = 3 AND from_app = 'native' AND nmb_version = 'dev+0123456789ab'"); n != 1 {
			t.Fatalf("round %d: %d history rows", round, n)
		}
		if n := selInt(t, c, "SELECT count(*) FROM sqlite_schema WHERE name = 'wifi_sample'"); n != 1 {
			t.Fatalf("round %d: table %d", round, n)
		}
		if err := s.AddWifiSamples(t.Context(), []WifiSample{{TS: t0.Add(time.Duration(round) * time.Minute), Iface: "wlan0", SignalDBm: -50}}); err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
		if err := c.Exec("PRAGMA user_version=2"); err != nil { // an older build opened it
			t.Fatal(err)
		}
	}
	s = b.open(t)
	rows, err := s.WifiSamples(t.Context(), t0, t0.Add(time.Hour), 10)
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows kept across opens: %d %v", len(rows), err)
	}
}

// The migrated table is the same as a new file's.
func TestMigrateV3EqualsNew(t *testing.T) {
	fresh := newBed(t)
	_ = fresh.open(t).Close()
	want := queryText(t, fresh.raw(t), "SELECT sql FROM sqlite_schema WHERE name = 'wifi_sample'")
	b := newBed(t)
	_ = b.open(t).Close()
	toV2(t, b)
	_ = b.open(t).Close()
	if got := queryText(t, b.raw(t), "SELECT sql FROM sqlite_schema WHERE name = 'wifi_sample'"); got != want {
		t.Fatalf("migrated %q, new %q", got, want)
	}
}

// A version-2 file without its native history row is still refused, not migrated.
func TestMigrateV3NeedsHistory(t *testing.T) {
	b := newBed(t)
	_ = b.open(t).Close()
	toV2(t, b)
	if err := b.raw(t).Exec("DELETE FROM schema_history"); err != nil {
		t.Fatal(err)
	}
	_, err := Open(b.opts())
	mustErrCode(t, err, store.ErrRefused, "native_without_history")
	if n := selInt(t, b.raw(t), "SELECT count(*) FROM sqlite_schema WHERE name = 'wifi_sample'"); n != 0 {
		t.Fatal("migrated a file without history")
	}
}

func TestWifiSamplesChecked(t *testing.T) {
	s := newBed(t).open(t)
	ok := WifiSample{TS: t0, Iface: "wlan0", SignalDBm: -61, SignalAvgDBm: store.Some[int64](-60),
		TxKbps: store.Some[int64](390000), RxKbps: store.Some[int64](6000), FreqMHz: store.Some[int64](5240)}
	for name, bad := range map[string]WifiSample{
		"iface":  {TS: t0, Iface: "wlan 0", SignalDBm: -50},
		"signal": {TS: t0, Iface: "wlan0", SignalDBm: 5},
		"avg":    {TS: t0, Iface: "wlan0", SignalDBm: -5, SignalAvgDBm: store.Some[int64](-300)},
		"kbps":   {TS: t0, Iface: "wlan0", SignalDBm: -5, TxKbps: store.Some[int64](-1)},
		"freq":   {TS: t0, Iface: "wlan0", SignalDBm: -5, FreqMHz: store.Some[int64](0)},
	} {
		if err := s.AddWifiSamples(t.Context(), []WifiSample{ok, bad}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := s.AddWifiSamples(t.Context(), []WifiSample{ok, ok}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.WifiSamples(t.Context(), t0, t0.Add(time.Minute), 10)
	if err != nil || len(rows) != 1 || rows[0] != ok {
		t.Fatalf("rows %+v %v", rows, err)
	}
}
