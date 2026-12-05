//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"

	"nmb/internal/clock"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
)

// offlineMax bounds the rows --results/--outages print from the database (the verb's bound).
const offlineMax = 1 << 16

// offline is --results/--outages while the daemon is stopped (package S-02x): the history
// database's persistent copy opened read-only (refused while the store runs), its rows printed
// one JSON object per line, oldest first. False: nothing could be read.
func (p Places) offline(outages bool) func(io.Writer) bool {
	return func(out io.Writer) bool {
		clk := clock.New(nil, nil)
		st, err := sqlite.Open(sqlite.Options{Dir: filepath.Join(p.RunRoot, historyFolder),
			PersistDir: filepath.Join(p.StateRoot, historyFolder), Mode: sqlite.ModeReadonly,
			Profile: sqlite.Profiles[historyProfile], Clock: clk})
		if err != nil {
			return false
		}
		defer func() { _ = st.Close() }()
		ctx, cancel := clk.WithTimeout(context.Background(), readTimeout*6)
		defer cancel()
		if outages {
			return printDBOutages(ctx, st, out)
		}
		return printDBSpeeds(ctx, st, out)
	}
}

func printDBSpeeds(ctx context.Context, st *sqlite.Store, out io.Writer) bool {
	after := int64(0)
	for n := 0; n < offlineMax; {
		xs, err := st.SpeedtestsSince(ctx, after, store.MaxPage)
		if err != nil {
			return false
		}
		for _, x := range xs {
			if !writeLine(out, rowOf(x)) {
				return false
			}
			after = x.ID
		}
		n += len(xs)
		if len(xs) < store.MaxPage {
			break
		}
	}
	return true
}

// dbOutage is one outage line: the list file's names (start_ts, end_ts in wall ms).
type dbOutage struct {
	ID          int64  `json:"id"`
	StartTS     int64  `json:"start_ts"`
	EndTS       int64  `json:"end_ts,omitempty"`
	DurationMs  int64  `json:"duration_ms,omitempty"`
	DurationSrc string `json:"duration_src,omitempty"`
	Cause       string `json:"cause,omitempty"`
}

func printDBOutages(ctx context.Context, st *sqlite.Store, out io.Writer) bool {
	rows, err := outageRowsOf(st)(ctx)
	if err != nil {
		return false
	}
	for _, o := range rows[:min(len(rows), offlineMax)] {
		l := dbOutage{ID: o.ID, StartTS: store.MS(o.Start), DurationMs: o.DurationMS.Or(0),
			DurationSrc: o.DurationSource.Or(""), Cause: o.CauseCode.Or("")}
		if e, ok := o.End.Get(); ok {
			l.EndTS = store.MS(e)
		}
		if !writeLine(out, l) {
			return false
		}
	}
	return true
}

func writeLine(out io.Writer, v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	_, err = out.Write(append(b, '\n'))
	return err == nil
}
