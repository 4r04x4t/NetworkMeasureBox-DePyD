//go:build !router

package fulld

import (
	"context"
	"time"

	"nmb/internal/report/llmbundle"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
)

// The AI summary's reads of the history database (package LLMB): every read is of the store's
// read pool and bounded in rows; nothing is written.

const (
	llmLostMax    = 200_000 // lost samples read in all
	llmPages      = 400     // pages of any one list
	llmEventsBack = 7 * 24 * time.Hour
	llmSpeedBack  = 7 * 24 * time.Hour
	llmMaxEvents  = 40
	llmWifiRows   = 2000
	minuteMs      = 60_000
)

// llmHistory reads the window [from, to] for the bundle.
func llmHistory(db *sqlite.Store) func(ctx context.Context, from, to int64) (llmbundle.History, error) {
	return func(ctx context.Context, from, to int64) (llmbundle.History, error) {
		var h llmbundle.History
		ts, err := loadTargets(ctx, db)
		if err != nil {
			return h, err
		}
		for _, t := range ts {
			if t.Enabled {
				h.Targets = append(h.Targets, llmbundle.Target{ID: t.ID, Addr: t.Addr, Label: t.Label, Role: t.Role})
			}
		}
		for _, step := range []func(context.Context, *sqlite.Store, *llmbundle.History, int64, int64) error{
			llmMinutes, llmLost, llmSpans, llmEvents, llmSetups, llmSpeeds, llmWifi, llmKV,
		} {
			if err := step(ctx, db, &h, from, to); err != nil {
				return h, err
			}
		}
		return h, nil
	}
}

func llmTime(t int64) time.Time { return time.UnixMilli(t) }

func llmMinutes(ctx context.Context, db *sqlite.Store, h *llmbundle.History, from, to int64) error {
	var cur store.Cursor
	for range llmPages {
		p, err := db.Minutes(ctx, llmTime(from), llmTime(to), store.None[int64](), cur, store.MaxPage)
		if err != nil {
			return err
		}
		for _, m := range p.Rows {
			h.Minutes = append(h.Minutes, llmbundle.Minute{Target: m.TargetID, TS: store.MS(m.TS), Sent: m.Sent, Lost: m.Lost,
				RTTMin: ptrOf(m.RTTMin), RTTAvg: ptrOf(m.RTTAvg), RTTMax: ptrOf(m.RTTMax)})
		}
		if cur = p.Next; cur == "" {
			return nil
		}
	}
	return nil
}

// llmLost reads the lost samples inside the minutes that lost something only.
func llmLost(ctx context.Context, db *sqlite.Store, h *llmbundle.History, _, _ int64) error {
	h.Lost = map[int64][]int64{}
	n := 0
	for _, m := range h.Minutes {
		if m.Lost == 0 || n >= llmLostMax {
			continue
		}
		var cur store.Cursor
		for range llmPages {
			p, err := db.Samples(ctx, store.Some(m.Target), llmTime(m.TS), llmTime(m.TS+minuteMs), cur, store.MaxPage)
			if err != nil {
				return err
			}
			n += llmLostOf(h, m.Target, p.Rows)
			if cur = p.Next; cur == "" {
				break
			}
		}
	}
	return nil
}

func llmSpans(ctx context.Context, db *sqlite.Store, h *llmbundle.History, from, to int64) error {
	all, err := outageRowsOf(db)(ctx)
	if err != nil {
		return err
	}
	for _, o := range all {
		s := llmbundle.Span{Start: store.MS(o.Start)}
		if e, ok := o.End.Get(); ok {
			s.End = store.MS(e)
		}
		if s.Start < to && (s.End == 0 || s.End > from) {
			h.Outages = append(h.Outages, s)
		}
	}
	var cur store.Cursor
	for range llmPages {
		p, err := db.OwnActions(ctx, llmTime(from), llmTime(to), cur, store.MaxPage)
		if err != nil {
			return err
		}
		for _, a := range p.Rows {
			s := llmbundle.Span{Start: store.MS(a.Start)}
			if e, ok := a.End.Get(); ok {
				s.End = store.MS(e)
			}
			h.OwnActions = append(h.OwnActions, s)
		}
		if cur = p.Next; cur == "" {
			return nil
		}
	}
	return nil
}

// llmLostOf adds the samples without an answer to h.Lost; it returns how many.
func llmLostOf(h *llmbundle.History, target int64, rows []store.Sample) int {
	n := 0
	for _, s := range rows {
		if _, ok := s.RTTus.Get(); !ok {
			h.Lost[target] = append(h.Lost[target], store.MS(s.TS))
			n++
		}
	}
	return n
}
