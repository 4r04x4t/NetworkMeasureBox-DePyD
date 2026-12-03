package store

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// MaxKVValue is the limit of kv.v (F-04b 3.5.1).
const MaxKVValue = 64 << 10

// DataUsed is the value of speedtest_data_used and speedtest_data_used_usb (F-04b 3.7):
// "YYYY-MM-DD|<MB with 1 decimal>", the date being the box's local date in its zone.
type DataUsed struct {
	Date string
	MB   float64
}

// EncodeDataUsed writes the registered format; MB is rounded to one decimal.
func EncodeDataUsed(d DataUsed) (string, error) {
	if _, err := time.Parse(time.DateOnly, d.Date); err != nil {
		return "", Invalid("date")
	}
	if !(d.MB >= 0) || d.MB > 1e12 {
		return "", Invalid("mb")
	}
	return d.Date + "|" + strconv.FormatFloat(d.MB, 'f', 1, 64), nil
}

// DecodeDataUsed reads the registered format strictly; Python's own values have the same form.
func DecodeDataUsed(v string) (DataUsed, error) {
	date, mb, ok := strings.Cut(v, "|")
	if !ok || len(v) > 64 {
		return DataUsed{}, Invalid("format")
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return DataUsed{}, Invalid("date")
	}
	f, err := strconv.ParseFloat(mb, 64)
	if err != nil || !(f >= 0) || f > 1e12 || strings.ContainsAny(mb, "eE+_ ") {
		return DataUsed{}, Invalid("mb")
	}
	return DataUsed{Date: date, MB: f}, nil
}

// KVKey is one registered key (F-04b 3.7); nothing else is written.
type KVKey struct {
	Name  string
	Check func(string) error
}

func checkCode(l CodeList) func(string) error { return l.Check }

func checkToken(limit int) func(string) error {
	return func(v string) error { return Token(v, limit) }
}

func checkDecimal(v string) error {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != v {
		return Invalid("decimal")
	}
	return nil
}

func checkJSON(v string) error { return JSONObject([]byte(v), MaxKVValue) }

func checkDataUsed(v string) error { _, err := DecodeDataUsed(v); return err }

func checkOverride(v string) error {
	if v == "auto" {
		return nil
	}
	return BoxMode.Check(v)
}

// Registered keys with fixed names.
var (
	KeyActiveMode        = KVKey{"active_mode", checkCode(BoxMode)}
	KeyActiveWANIface    = KVKey{"active_wan_iface", checkToken(limIfname)}
	KeyOverrideMode      = KVKey{"override_mode", checkOverride}
	KeyTrafficVisibility = KVKey{"traffic_visibility", checkToken(limSource)}
	KeySilentFirstHops   = KVKey{"silent_first_hops", checkJSON}
	KeyPPPPeersSeen      = KVKey{"ppp_peers_seen", checkJSON}
	KeyDataUsed          = KVKey{"speedtest_data_used", checkDataUsed}
	KeyDataUsedUSB       = KVKey{"speedtest_data_used_usb", checkDataUsed}
	KeyCollectorSpeedID  = KVKey{"collector_last_speed_id", checkDecimal}
	KeyCollectorEventID  = KVKey{"collector_last_event_id", checkDecimal}
	KeyCollectorCorrID   = KVKey{"collector_last_correction_id", checkDecimal}
	KeyCollectorPingHour = KVKey{"collector_last_ping_hour", checkDecimal}
	KeyCollectorDiagTS   = KVKey{"collector_last_diag_ts", checkDecimal}
	KeyCollectorStatus   = KVKey{"collector_status", checkJSON}
)

// KeyTelegramLang is the language of one chat (F-04b 3.7); chat ids are decimal, possibly
// negative (groups).
func KeyTelegramLang(chat int64) KVKey {
	return KVKey{fmt.Sprintf("telegram_lang_%d", chat), checkToken(16)}
}

// ReadOnlyKeys are written by the store itself only (db_id, id_hw:*, the markers).
func ReadOnlyKey(name string) bool {
	return name == "db_id" || strings.HasPrefix(name, "id_hw:") || strings.HasPrefix(name, "data_correction_") ||
		strings.HasPrefix(name, "setup_backfill_")
}
