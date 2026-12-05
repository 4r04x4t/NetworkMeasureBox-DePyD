package export

import (
	"strconv"
	"time"
)

// Kind is one of the five exports (REQ-RE-0295).
type Kind uint8

// The exports.
const (
	KindPing Kind = iota + 1
	KindSpeed
	KindSpeedDetailed
	KindOutages
	KindEvents
)

// DefaultSpan gives the span of an export without a range: ping and outages the last 24 hours,
// the others everything (server.py@7b7b05b:510-511).
func (k Kind) DefaultSpan() int64 {
	if k == KindPing || k == KindOutages {
		return DefaultDay
	}
	return DefaultEverything
}

// stem is the fixed part of the file name (F-04e 4.14: Python's names kept).
func (k Kind) stem() string {
	switch k {
	case KindPing:
		return "ping_telemetry"
	case KindSpeed:
		return "speedtests_history"
	case KindSpeedDetailed:
		return "nmb_speedtests_detailed"
	case KindOutages:
		return "nmb_outages"
	case KindEvents:
		return "nmb_events"
	}
	return ""
}

const fileSuffix = ".csv"

// FileName gives the download name of an export: the kind's fixed word, for the detailed CSV
// today's UTC date, and for an asked range "_<from>_<to>" as YYYYmmdd-HHMM UTC (REQ-CL-0017,
// REQ-CL-0201). It is built from the kind and from integers only, so it holds ASCII letters,
// digits, '_', '-' and '.' and nothing of a request (RT-EXP-1 5.3). ok is false for an unknown
// kind or a time without a calendar form.
func FileName(k Kind, r Range, nowMs int64) (name string, ok bool) {
	name = k.stem()
	if name == "" || !calendar(nowMs) {
		return "", false
	}
	if k == KindSpeedDetailed {
		name += "_" + time.UnixMilli(nowMs).UTC().Format("2006-01-02")
	}
	if r.Asked {
		if !calendar(r.Start) || !calendar(r.End) {
			return "", false
		}
		name += "_" + minuteStamp(r.Start) + "_" + minuteStamp(r.End)
	}
	return name + fileSuffix, true
}

// calendar reports whether ms is a time of years 1970 to 9999, the times a range can hold.
func calendar(ms int64) bool { return ms >= 0 && ms <= maxISOMs }

func minuteStamp(ms int64) string { return time.UnixMilli(ms).UTC().Format("20060102-1504") }

// RangeHeader gives the value of the answer's X-NMB-Range header: the range used, after any
// cap, as "<from_ms>-<to_ms>" (F-04e 4.14).
func RangeHeader(r Range) string {
	return strconv.FormatInt(r.Start, 10) + "-" + strconv.FormatInt(r.End, 10)
}
