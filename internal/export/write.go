package export

import (
	"context"
	"errors"
	"fmt"
	"io"

	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

// Key is the position of the last row of a page in the order of its export: the row's time and
// its id (ping: the minute and the target id). The zero Key is "before the first row".
type Key struct {
	TS, ID int64
	Valid  bool
}

// Pager is the source of an export's rows (brief R-02 4.1). It is made for one range and one
// order: ping minutes oldest first by (minute, target id); speed rows and events newest first.
// Next returns at most limit rows after the key and the key of the last one; no rows means the
// end. Each call is one short read that is finished when it returns, so nothing in the store
// stays open while the rows are written to a slow client (REQ-CL-0142, KF-0111). The
// implementations come with C-02 (database) and RT-EXP-1a (router files).
type Pager[T any] interface {
	Next(ctx context.Context, after Key, limit int) (rows []T, last Key, err error)
}

// PageRows is the number of rows read and written at a time (csv_export.py@7b7b05b:138).
const PageRows = 2000

// ErrPager is returned when the source broke the Pager contract (no source, more rows than
// asked, a key that is not valid, or a key that does not move forward in the export's order):
// the export stops instead of looping or growing.
var ErrPager = errors.New("export: the row source broke the paging contract")

// Options are the settings and lookups an export uses, all passed in.
type Options struct {
	// Contract holds the owner's speeds in bit/s (0: not set, nothing is judged or shared).
	Contract statuscode.Contract
	// ISPName is the configured ISP name, "" when none is set (the caller drops placeholders).
	ISPName string
	// BoxID is the box's id for rows that store none.
	BoxID string
	// IsLocal is C-05's address rule, for the LAN scope of a speed test (nil: no address is local).
	IsLocal statuscode.IsLocal
	// Setup is C-11's side; nil leaves the setup cells that need it empty.
	Setup *Setup
}

// WritePing writes the per-minute ping CSV (REQ-RE-0295, REQ-CL-0151).
func WritePing(ctx context.Context, out io.Writer, src Pager[PingMinute], o Options) error {
	if err := o.Setup.check(); err != nil {
		return err
	}
	return write(ctx, out, PingColumns(), oldestFirst, src, func(w *Writer, m *PingMinute) { pingRow(w, m, o.Setup) })
}

// WriteSpeed writes the speed test CSV (REQ-RE-0296).
func WriteSpeed(ctx context.Context, out io.Writer, src Pager[speedstore.Row], o Options) error {
	return write(ctx, out, SpeedColumns(), newestFirst, src, func(w *Writer, r *speedstore.Row) { speedRow(w, r, &o) })
}

// WriteEvents writes the event CSV. The caller gives it to the logged-in owner only: event
// details can name settings (REQ-CL-0015).
func WriteEvents(ctx context.Context, out io.Writer, src Pager[Event]) error {
	return write(ctx, out, EventColumns(), newestFirst, src, eventRow)
}

// order is the direction in which the keys of an export's pages move.
type order bool

const (
	oldestFirst order = true  // ping minutes: each page's key after the one before
	newestFirst order = false // speed rows and events: each page's key before the one before
)

// less orders keys by time, then id.
func (k Key) less(o Key) bool {
	return k.TS < o.TS || (k.TS == o.TS && k.ID < o.ID)
}

// moves reports whether next is a valid key strictly past prev in the order dir; the first
// page (prev not valid) may start anywhere. A key that stays, goes back or goes round is
// refused, so no source can make an export endless (REQ-CL-0142, KF-0111).
func (dir order) moves(prev, next Key) bool {
	switch {
	case !next.Valid:
		return false
	case !prev.Valid:
		return true
	case dir == oldestFirst:
		return prev.less(next)
	}
	return next.less(prev)
}

// write is the one loop of every export: the header, then page after page. A page is read
// whole, then written and flushed before the next read, so memory holds one page and one
// buffer whatever the range (brief 4.6).
func write[T any](ctx context.Context, out io.Writer, header []string, dir order, src Pager[T], row func(*Writer, *T)) error {
	if src == nil {
		return ErrPager
	}
	w := NewWriter(out, Plain())
	for _, name := range header {
		w.Text(name)
	}
	w.EndRow()
	var after Key
	for {
		if err := w.Flush(); err != nil {
			return fmt.Errorf("export: writing: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, last, err := src.Next(ctx, after, PageRows)
		if err != nil {
			return fmt.Errorf("export: reading a page: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		if len(rows) > PageRows || !dir.moves(after, last) {
			return ErrPager
		}
		for i := range rows {
			row(w, &rows[i])
		}
		after = last
	}
}
