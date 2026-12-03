package sqlite

import (
	"context"
	"fmt"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

// Schema version 3 (brief N-07a): wifi_sample, the Wi-Fi link beside the probe. The DDL is the
// same text as in schema.sql (TestWifiDDLInSchema), so a migrated file and a new one are equal.
const wifiSampleDDL = `CREATE TABLE IF NOT EXISTS wifi_sample (
    ts             INTEGER NOT NULL,
    iface          TEXT NOT NULL,
    signal_dbm     INTEGER NOT NULL,
    signal_avg_dbm INTEGER,
    tx_kbps        INTEGER,
    rx_kbps        INTEGER,
    freq_mhz       INTEGER,
    PRIMARY KEY (iface, ts)
) WITHOUT ROWID;`

const (
	insWifi = "INSERT INTO wifi_sample(ts, iface, signal_dbm, signal_avg_dbm, tx_kbps, rx_kbps, freq_mhz) " +
		"VALUES(?, ?, ?, ?, ?, ?, ?) ON CONFLICT(iface, ts) DO NOTHING"
	selWifi = "SELECT ts, iface, signal_dbm, signal_avg_dbm, tx_kbps, rx_kbps, freq_mhz FROM wifi_sample " +
		"WHERE ts >= ?1 AND ts < ?2 ORDER BY ts, iface LIMIT ?3"
	// The kernel's signal is an s8 dBm; a reading outside these bounds is not a reading.
	minDBm = -127
	maxDBm = 0
	// The largest bit rate and frequency kept (an 802.11be link is under 50 Gbit/s; 7 GHz band).
	maxKbps = 100_000_000
	maxMHz  = 100_000
)

// WifiSample is one minute's Wi-Fi link of a station interface; no network name, no address.
type WifiSample struct {
	TS           time.Time
	Iface        string
	SignalDBm    int64
	SignalAvgDBm store.Opt[int64]
	TxKbps       store.Opt[int64]
	RxKbps       store.Opt[int64]
	FreqMHz      store.Opt[int64]
}

func checkWifi(x WifiSample) error {
	if !ifnameOK(x.Iface) {
		return store.Invalid("iface")
	}
	if x.SignalDBm < minDBm || x.SignalDBm > maxDBm {
		return store.Invalid("signal_dbm")
	}
	if v, ok := x.SignalAvgDBm.Get(); ok && (v < minDBm || v > maxDBm) {
		return store.Invalid("signal_avg_dbm")
	}
	for _, o := range []store.Opt[int64]{x.TxKbps, x.RxKbps} {
		if v, ok := o.Get(); ok && (v < 0 || v > maxKbps) {
			return store.Invalid("kbps")
		}
	}
	if v, ok := x.FreqMHz.Get(); ok && (v <= 0 || v > maxMHz) {
		return store.Invalid("freq_mhz")
	}
	return nil
}

// ifnameOK accepts a Linux interface name: 1 to 15 bytes of letters, digits, '.', '-' and '_'.
func ifnameOK(s string) bool {
	if len(s) == 0 || len(s) > 15 {
		return false
	}
	for _, c := range []byte(s) {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

// AddWifiSamples stores Wi-Fi readings in one transaction; a reading already stored for the same
// interface and time is kept.
func (s *Store) AddWifiSamples(ctx context.Context, rows []WifiSample) error {
	for _, x := range rows {
		if err := checkWifi(x); err != nil {
			return err
		}
	}
	return s.write(ctx, len(rows), func(w *wtx) error {
		for _, x := range rows {
			if _, err := w.s.exec(insWifi, store.MS(x.TS), x.Iface, x.SignalDBm, x.SignalAvgDBm.Arg(),
				x.TxKbps.Arg(), x.RxKbps.Arg(), x.FreqMHz.Arg()); err != nil {
				return err
			}
		}
		return nil
	})
}

// WifiSamples reads at most limit readings of [from, to), oldest first.
func (s *Store) WifiSamples(ctx context.Context, from, to time.Time, limit int) ([]WifiSample, error) {
	if err := checkLimit(limit); err != nil {
		return nil, err
	}
	var rows []WifiSample
	err := s.read(ctx, func(r *stmts) error {
		return r.query(selWifi, func(st *sq.Stmt) error {
			rows = append(rows, WifiSample{TS: store.FromMS(st.ColumnInt64(0)), Iface: st.ColumnText(1), SignalDBm: st.ColumnInt64(2),
				SignalAvgDBm: optInt(st, 3), TxKbps: optInt(st, 4), RxKbps: optInt(st, 5), FreqMHz: optInt(st, 6)})
			return nil
		}, store.MS(from), store.MS(to), int64(limit))
	})
	return rows, err
}

// migrateV3 brings a native version-2 file to version 3: it adds wifi_sample and the
// schema_history row in one transaction. It is idempotent: a file that has both (or that an
// older build set back to user_version 2) gets nothing twice. A file without a native history
// row is left to checkOld, which refuses it.
func (s *Store) migrateV3(uv int64, version store.Opt[string]) error {
	if uv == SchemaVersion {
		return nil
	}
	native, err := s.count("SELECT count(*) FROM schema_history WHERE to_version IN (2, 3)")
	if err != nil || native == 0 {
		return nil
	}
	done, err := s.count("SELECT count(*) FROM schema_history WHERE to_version = 3")
	if err != nil {
		return store.Refused("io_error", err)
	}
	if err := s.w.c.Exec("BEGIN IMMEDIATE"); err != nil {
		return store.Refused("io_error", err)
	}
	err = s.w.c.Exec(wifiSampleDDL)
	if err == nil && done == 0 {
		_, err = s.w.exec("INSERT INTO schema_history(ts, from_version, to_version, from_app, nmb_version, detail) "+
			"VALUES(?, 2, 3, 'native', ?, NULL)", store.MS(s.clk.Wall()), version.Arg())
	}
	if err != nil {
		_ = s.w.c.Exec("ROLLBACK")
		return store.Refused("migration_failed", fmt.Errorf("version 3: %w", err))
	}
	if err := s.w.c.Exec("COMMIT"); err != nil {
		return store.Refused("migration_failed", err)
	}
	return nil
}
