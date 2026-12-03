package sqlite

import (
	"context"
	"encoding/json"
	"time"

	"nmb/internal/store"
)

// maintainer runs the store's own schedule on the Clock (brief 2.7, 2.14, 4.2): rollup every
// RollupEvery, prune and cap every PruneEvery, a snapshot SnapshotEvery of Mono after open and
// after each attempt (SnapshotRetry after a failure). Wall steps do not move it.
type maintainer struct {
	stop chan struct{}
	done chan struct{}
	// Synced tells the prune whether the wall clock is synchronised (ClockSync().synced of
	// F-04d 4.9.1); nil = never synchronised, so nothing is deleted by age.
	synced func() bool
}

func (s *Store) startMaint(synced func() bool) {
	m := &maintainer{stop: make(chan struct{}), done: make(chan struct{}), synced: synced}
	s.maint = m
	go s.maintLoop(m)
}

func (s *Store) maintLoop(m *maintainer) {
	defer close(m.done)
	roll := s.clk.NewTicker(RollupEvery)
	defer roll.Stop()
	prune := s.clk.NewTicker(PruneEvery)
	defer prune.Stop()
	var snap <-chan time.Time
	var snapT interface{ Stop() bool }
	if s.pdir != nil && s.mode == ModeLive {
		t := s.clk.NewTimer(SnapshotEvery)
		snap, snapT = t.C(), t
	}
	defer func() {
		if snapT != nil {
			snapT.Stop()
		}
	}()
	ctx := context.Background()
	for {
		select {
		case <-m.stop:
			return
		case <-roll.C():
			_, _ = s.Rollup(ctx, s.clk.Wall())
		case <-prune.C():
			_, _ = s.Rollup(ctx, s.clk.Wall())
			_, _ = s.Prune(ctx, s.clk.Wall(), m.synced != nil && m.synced())
		case <-snap:
			next := SnapshotEvery
			if s.snapshot(ctx) != nil {
				next = SnapshotRetry
			}
			t := s.clk.NewTimer(next)
			snap, snapT = t.C(), t
		}
	}
}

// mwrite is a write of the store's own maintenance: it still runs while Close drains.
func (s *Store) mwrite(ctx context.Context, rows int, fn func(*wtx) error) error {
	return s.submit(ctx, &wreq{rows: max(rows, 1), maint: true, fn: fn, done: make(chan error, 1)})
}

func (s *Store) mwriteRaw(ctx context.Context, fn func(*wtx) error) error {
	return s.submit(ctx, &wreq{rows: 1, raw: true, maint: true, fn: fn, done: make(chan error, 1)})
}

// event writes one of the store's own events (brief 2.13); a failure is not the caller's.
func (s *Store) event(kind, sev string, params map[string]any) {
	s.eventCtx(context.Background(), kind, sev, params)
}

func (s *Store) eventCtx(ctx context.Context, kind, sev string, params map[string]any) {
	var p []byte
	if params != nil {
		p, _ = json.Marshal(params)
	}
	e, err := store.NormalizeEvent(store.Event{TS: s.clk.Wall(), Severity: sev, Source: "db", Kind: kind, Params: p})
	if err != nil {
		return
	}
	_ = s.mwrite(ctx, 1, func(w *wtx) error {
		id, err := w.nextID("event")
		if err != nil {
			return err
		}
		_, err = w.s.exec(insEvent, id, store.MS(e.TS), e.Severity, e.Source, e.Kind, nil, e.Params)
		return err
	})
}
