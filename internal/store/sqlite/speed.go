package sqlite

import (
	"context"
	"strings"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

// speedCols are the speedtest columns the store writes and reads, in this order (F-04b 3.5.5).
// engine is always written explicitly (T-NULL-2).
var speedCols = []string{
	"id", "ts", "trigger", "status", "engine",
	"server_id", "server_name", "server_host", "server_location", "server_ip", "colo",
	"down_bps", "up_bps", "ping_us", "jitter_us", "loss_pct",
	"down_loaded_lat_ms", "up_loaded_lat_ms", "bufferbloat_grade", "bufferbloat_delta_ms",
	"result_url", "raw_json", "error",
	"connection_type", "connection_type_source", "client_ip", "client_ipv6", "client_ip_source",
	"client_ip_checked_ts", "bound_iface", "bound_ip", "retransmits", "tcp_window", "cycle_ts",
	"duration_ms", "nmb_version", "box_mode", "uplink_kind", "isp_path", "setup_source",
	"reason_code", "engine_version", "bytes_down", "bytes_up", "streams_down", "streams_up",
	"ip_version", "gate_visible", "gate_peak_kbps", "cpu_peak_pct", "box_uid",
	"isp_name", "isp_name_source", "user_agent_custom",
}

var (
	insSpeed = "INSERT INTO speedtest(" + strings.Join(speedCols, ", ") + ") VALUES(?" +
		strings.Repeat(", ?", len(speedCols)-1) + ")"
	selSpeed = "SELECT " + strings.Join(speedCols, ", ") + " FROM speedtest "
)

func speedArgs(x store.Speedtest) []any {
	return []any{
		x.ID, store.MS(x.TS), x.Trigger, x.Status, x.Engine,
		x.ServerID.Arg(), x.ServerName.Arg(), x.ServerHost.Arg(), x.ServerLocation.Arg(), x.ServerIP.Arg(), x.Colo.Arg(),
		x.DownBps.Arg(), x.UpBps.Arg(), x.PingUs.Arg(), x.JitterUs.Arg(), x.LossPct.Arg(),
		x.DownLoadedLatMS.Arg(), x.UpLoadedLatMS.Arg(), x.BufferbloatGrade.Arg(), x.BufferbloatDeltaMS.Arg(),
		x.ResultURL.Arg(), x.RawJSON, x.Error.Arg(),
		x.ConnectionType.Arg(), x.ConnectionTypeSource.Arg(), x.ClientIP.Arg(), x.ClientIPv6.Arg(), x.ClientIPSource.Arg(),
		tsArg(x.ClientIPCheckedTS), x.BoundIface.Arg(), x.BoundIP.Arg(), x.Retransmits.Arg(), x.TCPWindow.Arg(), tsArg(x.CycleTS),
		x.DurationMS.Arg(), x.NMBVersion.Arg(), x.Setup.BoxMode.Arg(), x.Setup.UplinkKind.Arg(), x.Setup.ISPPath.Arg(), x.Setup.SetupSource.Arg(),
		x.ReasonCode.Arg(), x.EngineVersion.Arg(), x.BytesDown.Arg(), x.BytesUp.Arg(), x.StreamsDown.Arg(), x.StreamsUp.Arg(),
		x.IPVersion.Arg(), boolArg(x.GateVisible), x.GatePeakKbps.Arg(), x.CPUPeakPct.Arg(), x.BoxUID.Arg(),
		x.ISPName.Arg(), x.ISPNameSource.Arg(), boolArg(x.UserAgentCustom),
	}
}

func scanSpeed(st *sq.Stmt) store.Speedtest {
	return store.Speedtest{
		ID: st.ColumnInt64(0), TS: store.FromMS(st.ColumnInt64(1)), Trigger: st.ColumnText(2), Status: st.ColumnText(3),
		Engine:   st.ColumnText(4),
		ServerID: optInt(st, 5), ServerName: optText(st, 6), ServerHost: optText(st, 7), ServerLocation: optText(st, 8),
		ServerIP: optText(st, 9), Colo: optText(st, 10),
		DownBps: optInt(st, 11), UpBps: optInt(st, 12), PingUs: optInt(st, 13), JitterUs: optInt(st, 14), LossPct: optFloat(st, 15),
		DownLoadedLatMS: optFloat(st, 16), UpLoadedLatMS: optFloat(st, 17), BufferbloatGrade: optText(st, 18),
		BufferbloatDeltaMS: optFloat(st, 19), ResultURL: optText(st, 20), RawJSON: rawBytes(st, 21), Error: optText(st, 22),
		ConnectionType: optText(st, 23), ConnectionTypeSource: optText(st, 24), ClientIP: optText(st, 25),
		ClientIPv6: optText(st, 26), ClientIPSource: optText(st, 27), ClientIPCheckedTS: optTime(st, 28),
		BoundIface: optText(st, 29), BoundIP: optText(st, 30), Retransmits: optInt(st, 31), TCPWindow: optText(st, 32),
		CycleTS: optTime(st, 33), DurationMS: optInt(st, 34), NMBVersion: optText(st, 35),
		Setup:      store.Setup{BoxMode: optText(st, 36), UplinkKind: optText(st, 37), ISPPath: optText(st, 38), SetupSource: optText(st, 39)},
		ReasonCode: optText(st, 40), EngineVersion: optText(st, 41), BytesDown: optInt(st, 42), BytesUp: optInt(st, 43),
		StreamsDown: optInt(st, 44), StreamsUp: optInt(st, 45), IPVersion: optInt(st, 46), GateVisible: optBool(st, 47),
		GatePeakKbps: optInt(st, 48), CPUPeakPct: optFloat(st, 49), BoxUID: optText(st, 50),
		ISPName: optText(st, 51), ISPNameSource: optText(st, 52), UserAgentCustom: optBool(st, 53),
	}
}

// AddSpeedtest stores one engine run and returns its id, which is never reused (F-04b 3.3.7).
func (s *Store) AddSpeedtest(ctx context.Context, x store.Speedtest) (int64, error) {
	x, err := store.NormalizeSpeedtest(x)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.write(ctx, 1, func(w *wtx) error {
		if id, err = w.nextID("speedtest"); err != nil {
			return err
		}
		x.ID = id
		_, err := w.s.exec(insSpeed, speedArgs(x)...)
		return err
	})
	return id, err
}

var selSpeedRange = selSpeed + "WHERE ts >= ?1 AND ts < ?2 AND (?3 = 0 OR ts > ?4 OR (ts = ?4 AND id > ?5)) ORDER BY ts, id LIMIT ?6"

// Speedtests reads the runs of [from, to) in time order as keyset pages.
func (s *Store) Speedtests(ctx context.Context, from, to time.Time, after store.Cursor, limit int) (store.Page[store.Speedtest], error) {
	var page store.Page[store.Speedtest]
	if err := checkLimit(limit); err != nil {
		return page, err
	}
	cur, more, err := decodeCursor(after, 2)
	if err != nil {
		return page, err
	}
	var rows []store.Speedtest
	err = s.read(ctx, func(r *stmts) error {
		return r.query(selSpeedRange, func(st *sq.Stmt) error { rows = append(rows, scanSpeed(st)); return nil },
			store.MS(from), store.MS(to), more, cur[0], cur[1], int64(limit+1))
	})
	return pageOf(rows, limit, func(x store.Speedtest) store.Cursor { return encodeCursor(store.MS(x.TS), x.ID) }), err
}

var selSpeedSince = selSpeed + "WHERE id > ? ORDER BY id LIMIT ?"

// SpeedtestsSince reads the runs with an id above id, in id order (the collector's cursor).
func (s *Store) SpeedtestsSince(ctx context.Context, id int64, limit int) ([]store.Speedtest, error) {
	if err := checkLimit(limit); err != nil {
		return nil, err
	}
	var rows []store.Speedtest
	err := s.read(ctx, func(r *stmts) error {
		return r.query(selSpeedSince, func(st *sq.Stmt) error { rows = append(rows, scanSpeed(st)); return nil }, id, int64(limit))
	})
	return rows, err
}

const selCorrSince = "SELECT id, speedtest_id, field, old_value, new_value, reason, ts FROM speedtest_correction WHERE id > ? ORDER BY id LIMIT ?"

// Correction is one speedtest_correction row (F-04b 3.5.6).
type Correction struct {
	ID          int64
	SpeedtestID int64
	Field       string
	OldValue    store.Opt[string]
	NewValue    store.Opt[string]
	Reason      string
	TS          time.Time
}

// CorrectionsSince reads corrections with an id above id (the collector's cursor).
func (s *Store) CorrectionsSince(ctx context.Context, id int64, limit int) ([]Correction, error) {
	if err := checkLimit(limit); err != nil {
		return nil, err
	}
	var rows []Correction
	err := s.read(ctx, func(r *stmts) error {
		return r.query(selCorrSince, func(st *sq.Stmt) error {
			rows = append(rows, Correction{ID: st.ColumnInt64(0), SpeedtestID: st.ColumnInt64(1), Field: st.ColumnText(2),
				OldValue: optText(st, 3), NewValue: optText(st, 4), Reason: st.ColumnText(5), TS: store.FromMS(st.ColumnInt64(6))})
			return nil
		}, id, int64(limit))
	})
	return rows, err
}

// LastSpeedtestID is the newest run's id (0: none); the web page's speed list starts there.
func (s *Store) LastSpeedtestID(ctx context.Context) (int64, error) {
	var id int64
	err := s.read(ctx, func(r *stmts) error {
		_, err := r.one("SELECT coalesce(max(id), 0) FROM speedtest", func(st *sq.Stmt) error { id = st.ColumnInt64(0); return nil })
		return err
	})
	return id, err
}
