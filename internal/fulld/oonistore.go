//go:build !router

package fulld

import (
	"context"
	"errors"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ooni"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
)

// ooniStore is the history store's ooni_measurement table as the OONI area uses it (package
// GAPS-LAST): a run's measurements are stored once, from its reports, and kept OONIDays.
type ooniStore struct {
	db  *sqlite.Store
	clk clock.Clock
}

// Measurements are a run's stored rows; ok false: none stored.
func (o ooniStore) Measurements(ctx context.Context, run string) ([]ooni.Measurement, bool, error) {
	rows, err := o.db.OONIMeasurements(ctx, run, sqlite.OONIRunMax)
	if err != nil || len(rows) == 0 {
		return nil, false, err
	}
	out := make([]ooni.Measurement, 0, len(rows))
	for _, r := range rows {
		out = append(out, ooni.Measurement{Test: r.Test, Input: r.Input.Or(""), Start: r.TS, Outcome: r.Outcome,
			Category: r.Category.Or(""), ASN: r.ASN.Or(""), CC: r.CC.Or("")})
	}
	return out, true, nil
}

// Fill stores a run's measurements; a run that started more than OONIDays ago is not stored
// (the prune would delete it again), nor one past the table's bound.
func (o ooniStore) Fill(ctx context.Context, run ooni.Run, ms []ooni.Measurement) error {
	at, err := time.Parse("20060102T150405Z", run.ID)
	if err != nil {
		return err
	}
	if o.clk.Wall().Sub(at) > sqlite.OONIDays*24*time.Hour {
		return errors.New("ooni: run older than the kept days")
	}
	rows := make([]sqlite.OONIMeasurement, 0, len(ms))
	for i, m := range ms {
		rows = append(rows, sqlite.OONIMeasurement{Seq: int64(i), TS: m.Start, Test: m.Test, Input: optStr(m.Input),
			Outcome: m.Outcome, Category: optStr(m.Category), ASN: optStr(m.ASN), CC: optStr(m.CC)})
	}
	return o.db.AddOONIMeasurements(ctx, run.ID, rows)
}

func optStr(s string) store.Opt[string] {
	if s == "" {
		return store.Opt[string]{}
	}
	return store.Some(s)
}
