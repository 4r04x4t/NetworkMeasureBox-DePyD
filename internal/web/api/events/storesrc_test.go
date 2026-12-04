//go:build !router

package events

import (
	"context"
	"testing"
	"time"

	"nmb/internal/export"
	"nmb/internal/store"
)

// The store source gives start and end events newest first in (ts, id) order, pages below a
// key, and says v2.
func TestStoreSourcePages(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	rows := []store.Outage{
		{ID: 1, Start: t0, End: store.Some(t0.Add(time.Minute)), CauseCode: store.Some("all_targets_lost"),
			DurationMS: store.Some[int64](60_000), DurationSource: store.Some("mono")},
		{ID: 2, Start: t0.Add(time.Hour), CauseCode: store.Some("all_targets_lost")},
	}
	src, err := NewStoreSource(func(context.Context) ([]store.Outage, error) { return rows, nil })
	if err != nil || src.CursorVersion() != cursorV2 {
		t.Fatal(err)
	}
	p, err := src.Next(t.Context(), export.Key{}, 2, Filter{})
	if err != nil || len(p.Events) != 2 || p.Events[0].ID != 4 || p.Events[1].ID != 3 || !p.Next.Valid {
		t.Fatalf("page 1 %+v %v", p, err)
	}
	p2, _ := src.Next(t.Context(), p.Next, 2, Filter{})
	if len(p2.Events) != 1 || p2.Events[0].ID != 2 || p2.Next.Valid {
		t.Fatalf("page 2 %+v", p2)
	}
	if d := p.Events[1].Params["duration_ms"]; d != int64(60_000) {
		t.Fatalf("end params %+v", p.Events[1].Params)
	}
}

// OPENS-1 item 3: the store's ooni_run rows are listed beside the outages in (ts, id) order, with
// their params, a kind filter finds them, and a row with an id out of range is left out.
func TestStoreSourceEventRows(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 3, 30, 0, 0, time.UTC)
	rows := []store.Outage{{ID: 1, Start: t0.Add(-time.Hour)}}
	ev := []store.Event{
		{ID: 7, TS: t0, Severity: "info", Source: "ooni", Kind: "ooni_run", Params: []byte(`{"outcome":"ok","anomalies":0}`)},
		{ID: 0, TS: t0, Severity: "info", Source: "ooni", Kind: "ooni_run", Params: []byte(`{}`)},
	}
	src, _ := NewStoreSource(func(context.Context) ([]store.Outage, error) { return rows, nil })
	src.WithEvents(func(context.Context) ([]store.Event, error) { return ev, nil })
	p, err := src.Next(t.Context(), export.Key{}, 10, Filter{})
	if err != nil || len(p.Events) != 2 || p.Events[0].Kind != "ooni_run" || p.Events[0].ID != maxSafe-7 || p.Events[0].Params["outcome"] != "ok" {
		t.Fatalf("%+v %v", p, err)
	}
	if p, _ := src.Next(t.Context(), export.Key{}, 10, Filter{Kind: "ooni_run"}); len(p.Events) != 1 {
		t.Fatalf("kind filter %+v", p)
	}
}
