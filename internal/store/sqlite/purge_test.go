package sqlite

import (
	"errors"
	"testing"
	"time"

	"nmb/internal/store"
)

// BOTP /purge: the measured rows older than N days go, the younger and the events stay; a purge
// without a synchronised clock, or with days out of bounds, deletes nothing.
func TestPurge(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	addN(t, s, t0.Add(-10*24*time.Hour), 10, time.Second)
	addN(t, s, t0.Add(-2*24*time.Hour), 7, time.Second)
	old := minimalSpeed()
	old.TS = t0.Add(-40 * 24 * time.Hour)
	if _, err := s.AddSpeedtest(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddEvent(t.Context(), store.Event{TS: t0.Add(-40 * 24 * time.Hour), Severity: "info", Source: "netd", Kind: "x_kind"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		synced bool
		days   int
	}{{false, 5}, {true, 0}, {true, PurgeMaxDays + 1}} {
		if _, err := s.Purge(t.Context(), t0, tc.synced, tc.days); !errors.Is(err, store.ErrRefused) {
			t.Fatalf("synced %v days %d: %v, want a refusal", tc.synced, tc.days, err)
		}
	}
	c := b.raw(t)
	if n := queryCount(t, c, "ping_sample"); n != 17 {
		t.Fatalf("a refused purge deleted rows: %d left", n)
	}
	r, err := s.Purge(t.Context(), t0, true, 5)
	if err != nil {
		t.Fatal(err)
	}
	if r["ping_sample"] != 10 || r["speedtest"] != 1 {
		t.Fatalf("purged %v", r)
	}
	if queryCount(t, c, "ping_sample") != 7 || queryCount(t, c, "speedtest") != 0 {
		t.Fatal("wrong rows left")
	}
	if queryCount(t, c, "event WHERE kind = 'x_kind'") != 1 || queryCount(t, c, "event WHERE kind = 'db_purged'") != 1 {
		t.Fatal("the evidence events must stay and the purge must be recorded")
	}
}
