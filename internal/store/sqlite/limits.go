package sqlite

import "time"

// Timings and limits of the lifecycle (brief C-02 2.14). Named constants until Blocked B11 gives
// Open tier parameters; spec/db/limits.json is their record.
const (
	SnapshotEvery      = 15 * time.Minute // REQ-AR-0039; not a setting (O-F04-226)
	SnapshotRetry      = 60 * time.Second
	SnapshotStepPages  = 4096 // committed F-04b 3.9 text until B1 is accepted
	SnapshotMaxRestart = 3
	RollupEvery        = 60 * time.Second
	// RollupSettle is the wait after a minute's end before it is computed: at least the probe's
	// flush interval (10 s) plus its timeout; M-01 gives the figure, this is the store's floor.
	RollupSettle    = 30 * time.Second
	RollupReopenWin = 10 * time.Minute // at open: minutes younger than the newest minute row minus this
	PruneEvery      = 5 * time.Minute
	SliceRaw        = time.Hour
	SliceRows       = 20000
	SkipEventEvery  = 24 * time.Hour // db_retention_skipped_clock coalesce
	RawKeep         = 72 * time.Hour // raw retention: frozen windows and dirty marks older than this are dropped
	CapMargin       = 4 << 20
	PersistName     = "nmb.db"
	TmpName         = "nmb.db.tmp"
	stampLayout     = "20060102T150405Z"
	day             = 24 * time.Hour
)

// retention is F-04b 3.8 per table (spec/db/retention.json): the time column, the days kept and
// whether the newest row before the horizon stays (it is the setup in force after it).
type retention struct {
	table, col string
	days       int
	keepLast   bool
	withoutRow bool
}

func retentions() []retention {
	return []retention{
		{"ping_sample", "ts", 3, false, true},
		{"iface_stat", "ts", 7, false, true},
		{"wifi_sample", "ts", 120, false, true},
		{"ooni_measurement", "ts", OONIDays, false, false},
		{"ping_minute", "ts", 120, false, true},
		{"event", "ts", 180, false, false},
		{"alert", "ts", 180, false, false},
		{"speedtest", "ts", 730, false, false},
		{"port_check", "ts", 730, false, false},
		{"outage", "start_ts", 730, false, false},
		{"own_action", "start_ts", 730, false, false},
		{"network_state", "ts", 730, true, false},
		{"time_zone_history", "ts", 730, true, false},
	}
}

// EvidenceDays is the retention of evidence event kinds (F-04c 3.4.5, 3.6.9).
const EvidenceDays = 730

// evidenceKinds are the kinds F-04c 3.4.5 marks `evidence` (at 90871b7); the newest row of each
// before the 730-day horizon is kept too (O-F04-223).
func evidenceKinds() []string {
	return []string{"mode_change", "mode_change_failed", "mode_setting_changed", "own_action_start",
		"own_action_end", "own_action_closed", "outage_start", "outage_end", "uplink_usb_fallback",
		"uplink_usb_fallback_end", "firewall_table_lost", "firewall_guard_unverified"}
}
