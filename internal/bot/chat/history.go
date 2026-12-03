package chat

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/watch"
)

type watchOutage = watch.Outage

// historyKept bounds the rows kept in memory (the newest are kept).
const historyKept = 5000

// history is the bot's copy of nmbd's speed rows: asked for once whole, then only the new
// ones (after the last id). It keeps the finished rows (ok or error) only.
type history struct {
	mu    sync.Mutex
	after int64
	rows  []nmbdctl.SpeedRow
}

// refresh asks nmbd for the rows after the last one seen.
func (h *history) refresh(ctx context.Context, n Nmbd) error {
	h.mu.Lock()
	after := h.after
	h.mu.Unlock()
	rows, err := n.Results(ctx, after)
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range rows {
		if r.ID <= h.after {
			continue // a row seen already (an answer of nmbd's that started anew is not trusted)
		}
		h.after = r.ID
		if r.Status == statusOK || r.Status == statusError {
			h.rows = append(h.rows, r)
		}
	}
	if len(h.rows) > historyKept {
		h.rows = slices.Clone(h.rows[len(h.rows)-historyKept:])
	}
	return err
}

// newest is the newest finished row.
func (h *history) newest() (nmbdctl.SpeedRow, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.rows) == 0 {
		return nmbdctl.SpeedRow{}, false
	}
	return h.rows[len(h.rows)-1], true
}

// perEngine is the newest finished row of each engine, in engine name order.
func (h *history) perEngine() []nmbdctl.SpeedRow {
	h.mu.Lock()
	defer h.mu.Unlock()
	last := map[string]nmbdctl.SpeedRow{}
	for _, r := range h.rows {
		last[r.Engine] = r
	}
	out := make([]nmbdctl.SpeedRow, 0, len(last))
	for _, r := range last {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b nmbdctl.SpeedRow) int { return strings.Compare(a.Engine, b.Engine) })
	return out
}

// since counts the finished rows from the wall time from (ms) on.
func (h *history) since(from int64) (ok, failed int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.rows {
		if r.TS < from {
			continue
		}
		if r.Status == statusOK {
			ok++
		} else {
			failed++
		}
	}
	return ok, failed
}

// SummaryWindow is the daily summary's window.
const SummaryWindow = 24 * time.Hour

// Summary is the daily summary at the wall time now (synchronised; the caller checks): the
// outages that ended or are open in the window with their time down, the tests finished in
// it, and the newest result of each engine. ok is false when nmbd did not answer.
func (b *Bot) Summary(ctx context.Context, now time.Time) (string, bool) {
	x := b.cfg.Texts
	rows, open, err := b.cfg.Nmbd.Outages(ctx)
	if err != nil || b.hist.refresh(ctx, b.cfg.Nmbd) != nil {
		return "", false
	}
	from := now.Add(-SummaryWindow).UnixMilli()
	n, down := 0, time.Duration(0)
	for _, r := range rows {
		if r.EndTS >= from {
			n++
			down += time.Duration(r.DurationMs) * time.Millisecond
		}
	}
	if open != nil {
		n++
		if open.TimeKnown() && open.StartTS > 0 {
			down += max(now.Sub(time.UnixMilli(max(open.StartTS, from))), 0)
		}
	}
	ok, failed := b.hist.since(from)
	lines := []string{x.fill("summary_head"),
		x.fill("summary_outages", "{n}", strconv.Itoa(n), "{total}", x.duration(down)),
		x.fill("summary_tests", "{ok}", strconv.Itoa(ok), "{failed}", strconv.Itoa(failed))}
	for _, r := range b.hist.perEngine() {
		lines = append(lines, x.resultLine(r))
	}
	return strings.Join(lines, "\n"), true
}
