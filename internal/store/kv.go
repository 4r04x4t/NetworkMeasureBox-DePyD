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

// kvKind is the value format of a registered key.
type kvKind int

const (
	kvNone kvKind = iota
	kvMode
	kvOverride
	kvIfname
	kvToken
	kvLang
	kvJSON
	kvDataUsed
	kvDecimal
)

// KVKey is one registered key (F-04b 3.7); nothing else is written.
type KVKey struct {
	Name string
	kind kvKind
}

// Check checks a value against the key's registered format.
func (k KVKey) Check(v string) error {
	switch k.kind {
	case kvMode:
		return BoxMode.Check(v)
	case kvOverride:
		if v == "auto" {
			return nil
		}
		return BoxMode.Check(v)
	case kvIfname:
		return Token(v, limIfname)
	case kvToken:
		return Token(v, limSource)
	case kvLang:
		return Token(v, 16)
	case kvJSON:
		return JSONObject([]byte(v), MaxKVValue)
	case kvDataUsed:
		_, err := DecodeDataUsed(v)
		return err
	case kvDecimal:
		return checkDecimal(v)
	}
	return Invalid("key")
}

func checkDecimal(v string) error {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != v {
		return Invalid("decimal")
	}
	return nil
}

// Registered keys with fixed names.
var (
	KeyActiveMode        = KVKey{"active_mode", kvMode}
	KeyActiveWANIface    = KVKey{"active_wan_iface", kvIfname}
	KeyOverrideMode      = KVKey{"override_mode", kvOverride}
	KeyTrafficVisibility = KVKey{"traffic_visibility", kvToken}
	KeySilentFirstHops   = KVKey{"silent_first_hops", kvJSON}
	KeyPPPPeersSeen      = KVKey{"ppp_peers_seen", kvJSON}
	KeyDataUsed          = KVKey{"speedtest_data_used", kvDataUsed}
	KeyDataUsedUSB       = KVKey{"speedtest_data_used_usb", kvDataUsed}
	KeyCollectorSpeedID  = KVKey{"collector_last_speed_id", kvDecimal}
	KeyCollectorEventID  = KVKey{"collector_last_event_id", kvDecimal}
	KeyCollectorCorrID   = KVKey{"collector_last_correction_id", kvDecimal}
	KeyCollectorPingHour = KVKey{"collector_last_ping_hour", kvDecimal}
	KeyCollectorDiagTS   = KVKey{"collector_last_diag_ts", kvDecimal}
	KeyCollectorStatus   = KVKey{"collector_status", kvJSON}
)

// KeyTelegramLang is the language of one chat (F-04b 3.7); chat ids are decimal, possibly
// negative (groups).
func KeyTelegramLang(chat int64) KVKey {
	return KVKey{fmt.Sprintf("telegram_lang_%d", chat), kvLang}
}

// StoreKey is a key the store writes itself (db_id, id_hw:*), readable through GetKV only.
func StoreKey(name string) KVKey { return KVKey{Name: name} }

// Registered reports whether the key has a format callers may write.
func (k KVKey) Registered() bool { return k.kind != kvNone }

// ReadOnlyKey reports a key written by the store itself only (db_id, id_hw:*, the markers).
func ReadOnlyKey(name string) bool {
	return name == "db_id" || strings.HasPrefix(name, "id_hw:") || strings.HasPrefix(name, "data_correction_") ||
		strings.HasPrefix(name, "setup_backfill_")
}
