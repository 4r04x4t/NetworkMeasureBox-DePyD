package sqlite

import (
	"context"
	"regexp"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

// Schema version 4 (package GAPS-LAST): ooni_measurement, OONI's measurements per run, kept
// OONIDays. The DDL is the same text as in schema.sql (TestOONIDDLInSchema).
const ooniMeasurementDDL = `CREATE TABLE IF NOT EXISTS ooni_measurement (
    id         INTEGER PRIMARY KEY,
    run_id     TEXT NOT NULL,
    seq        INTEGER NOT NULL,
    ts         INTEGER NOT NULL,
    test       TEXT NOT NULL,
    input      TEXT,
    outcome    TEXT NOT NULL,
    category   TEXT,
    asn        TEXT,
    cc         TEXT,
    UNIQUE (run_id, seq)
);
CREATE INDEX IF NOT EXISTS ooni_measurement_ts ON ooni_measurement(ts);`

const (
	insOONI = "INSERT INTO ooni_measurement(run_id, seq, ts, test, input, outcome, category, asn, cc) " +
		"VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(run_id, seq) DO NOTHING"
	selOONI = "SELECT seq, ts, test, input, outcome, category, asn, cc FROM ooni_measurement " +
		"WHERE run_id = ?1 ORDER BY seq LIMIT ?2"
	// OONIDays is how long a measurement is kept.
	OONIDays = 90
	// OONIRunMax bounds the measurements of one run (ooni.MeasurementMax per report file, a
	// run has a few experiments).
	OONIRunMax   = 20000
	ooniInputMax = 2048
)

var (
	reOONIRun  = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)
	reOONITest = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	reOONICat  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	reOONIASN  = regexp.MustCompile(`^AS[0-9]{1,10}$`)
	reOONICC   = regexp.MustCompile(`^[A-Z]{2}$`)
)

// OONIMeasurement is one stored measurement of a run: facts only, as ooni.Measurement.
type OONIMeasurement struct {
	Seq      int64
	TS       time.Time
	Test     string
	Input    store.Opt[string]
	Outcome  string
	Category store.Opt[string]
	ASN      store.Opt[string]
	CC       store.Opt[string]
}

func checkOONI(run string, x OONIMeasurement) error {
	switch {
	case !reOONIRun.MatchString(run):
		return store.Invalid("run_id")
	case x.Seq < 0 || x.Seq >= OONIRunMax:
		return store.Invalid("seq")
	case !reOONITest.MatchString(x.Test):
		return store.Invalid("test")
	case x.Outcome != "ok" && x.Outcome != "anomaly" && x.Outcome != "failed":
		return store.Invalid("outcome")
	case !optMatch(x.Category, reOONICat) || !optMatch(x.ASN, reOONIASN) || !optMatch(x.CC, reOONICC):
		return store.Invalid("category")
	}
	if v, ok := x.Input.Get(); ok && (len(v) > ooniInputMax || !printableASCII(v)) {
		return store.Invalid("input")
	}
	return nil
}

func optMatch(o store.Opt[string], re *regexp.Regexp) bool {
	v, ok := o.Get()
	return !ok || re.MatchString(v)
}

func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// AddOONIMeasurements stores a run's measurements in one transaction; a row already stored for
// the same run and place is kept, so filling a run again adds nothing.
func (s *Store) AddOONIMeasurements(ctx context.Context, run string, rows []OONIMeasurement) error {
	if len(rows) > OONIRunMax {
		return store.Invalid("rows")
	}
	for _, x := range rows {
		if err := checkOONI(run, x); err != nil {
			return err
		}
	}
	return s.write(ctx, len(rows), func(w *wtx) error {
		for _, x := range rows {
			if _, err := w.s.exec(insOONI, run, x.Seq, store.MS(x.TS), x.Test, x.Input.Arg(), x.Outcome,
				x.Category.Arg(), x.ASN.Arg(), x.CC.Arg()); err != nil {
				return err
			}
		}
		return nil
	})
}

// OONIMeasurements reads at most limit measurements of a run in their order.
func (s *Store) OONIMeasurements(ctx context.Context, run string, limit int) ([]OONIMeasurement, error) {
	if !reOONIRun.MatchString(run) {
		return nil, store.Invalid("run_id")
	}
	if limit <= 0 || limit > OONIRunMax {
		return nil, store.Invalid("limit")
	}
	var rows []OONIMeasurement
	err := s.read(ctx, func(r *stmts) error {
		return r.query(selOONI, func(st *sq.Stmt) error {
			rows = append(rows, OONIMeasurement{Seq: st.ColumnInt64(0), TS: store.FromMS(st.ColumnInt64(1)), Test: st.ColumnText(2),
				Input: optText(st, 3), Outcome: st.ColumnText(4), Category: optText(st, 5), ASN: optText(st, 6), CC: optText(st, 7)})
			return nil
		}, run, int64(limit))
	})
	return rows, err
}
