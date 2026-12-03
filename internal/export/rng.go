package export

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Range is the time span of an export, both ends included, in Unix milliseconds (UTC).
type Range struct {
	Start, End int64
	// Asked: the request named a range (from, to, days or hours), so the file name carries it.
	Asked bool
}

// Query holds the four range parameters as the request gave them; "" is absent. The route
// passes the first value of each, undecoded beyond its own query rule.
type Query struct{ From, To, Days, Hours string }

// ErrRange is the error of every refused range; the route answers 400 "invalid".
var ErrRange = errors.New("export: invalid range")

// Reasons of a refused range (data for the log and the tests, never shown as text).
const (
	ReasonTooLong  = "too_long"
	ReasonFrom     = "bad_from"
	ReasonTo       = "bad_to"
	ReasonDays     = "bad_days"
	ReasonHours    = "bad_hours"
	ReasonBoth     = "both_forms"
	ReasonOrder    = "from_after_to"
	ReasonNow      = "bad_now"
	ReasonDefault  = "bad_default"
	maxParamBytes  = 64 // brief R-02 section 5
	msPerDay       = 86_400_000
	msPerMinute    = 60_000
	msPerHundredH  = 36_000  // 0.01 hour
	msPerHundredD  = 864_000 // 0.01 day
	maxDaysHundred = 365_000 // 3650 days (F04e-R04)
	maxHourHundred = 8_760_000
)

// Default spans of an export without a range (server.py@7b7b05b:510-511).
const (
	DefaultDay        int64 = msPerDay // ping and outages: the last 24 hours
	DefaultEverything int64 = 0        // speed, detailed, events: everything up to now
)

// Day caps of the ping export (REQ-CL-0143, F04e-R02).
const (
	PingDaysPublic  = 31
	PingDaysSession = 120
)

func refuse(reason string) error { return fmt.Errorf("%w: %s", ErrRange, reason) }

// ParseRange reads the range of a request (F04e-R04; csv_export.py@7b7b05b:30-65, corrected):
// from/to as ASCII YYYY-MM-DD, an RFC 3339 time or ASCII epoch milliseconds, or days
// (0.01-3650) or hours (0.01-87600) back from now. Both forms together, days with hours, and a
// start after the end are refused. A date as "to" means the end of that UTC day. Without any
// parameter the range is the last defaultSpanMs before now (DefaultEverything: from 0).
func ParseRange(q Query, nowMs, defaultSpanMs int64) (Range, error) {
	if nowMs < 0 || nowMs > maxISOMs {
		return Range{}, refuse(ReasonNow)
	}
	if defaultSpanMs < 0 {
		return Range{}, refuse(ReasonDefault)
	}
	asked, err := checkForms(q)
	if err != nil {
		return Range{}, err
	}
	r := Range{End: nowMs, Asked: asked}
	if q.To != "" {
		end, ok := stamp(q.To, true)
		if !ok {
			return Range{}, refuse(ReasonTo)
		}
		r.End = end
	}
	start, err := startOf(q, r.End, defaultSpanMs)
	if err != nil {
		return Range{}, err
	}
	r.Start = max(start, 0)
	if r.Start > r.End {
		return Range{}, refuse(ReasonOrder)
	}
	return r, nil
}

// checkForms bounds the four values and refuses a mix of the forms; asked is true when any
// parameter was given.
func checkForms(q Query) (asked bool, err error) {
	for _, v := range []string{q.From, q.To, q.Days, q.Hours} {
		if len(v) > maxParamBytes {
			return false, refuse(ReasonTooLong)
		}
	}
	abs, rel := q.From != "" || q.To != "", q.Days != "" || q.Hours != ""
	if (abs && rel) || (q.Days != "" && q.Hours != "") {
		return false, refuse(ReasonBoth)
	}
	return abs || rel, nil
}

// startOf gives the start for the end already known. With only "to", or with nothing, the
// start is the default span before the end, as Python has it (csv_export.py@7b7b05b:62).
func startOf(q Query, end, defaultSpanMs int64) (int64, error) {
	switch {
	case q.From != "":
		start, ok := stamp(q.From, false)
		if !ok {
			return 0, refuse(ReasonFrom)
		}
		return start, nil
	case q.Days != "" || q.Hours != "":
		return relative(q, end)
	case defaultSpanMs == DefaultEverything || defaultSpanMs > end:
		return 0, nil
	}
	return end - defaultSpanMs, nil
}

// relative gives the start of a days or hours range ending now.
func relative(q Query, nowMs int64) (int64, error) {
	if q.Days != "" {
		n, ok := hundredths(q.Days, maxDaysHundred)
		if !ok {
			return 0, refuse(ReasonDays)
		}
		return nowMs - n*msPerHundredD, nil
	}
	n, ok := hundredths(q.Hours, maxHourHundred)
	if !ok {
		return 0, refuse(ReasonHours)
	}
	return nowMs - n*msPerHundredH, nil
}

// hundredths reads [0-9]+(\.[0-9]{1,2})? as hundredths, within 1..limit (so 0, nan, inf, signs
// and exponents are refused; KF-0406: ASCII digits only).
func hundredths(s string, limit int64) (int64, bool) {
	whole, frac, found := strings.Cut(s, ".")
	if found && (frac == "" || len(frac) > 2) {
		return 0, false
	}
	w, ok := digits(whole)
	if !ok || w > limit {
		return 0, false
	}
	f, ok := digits(frac + "00"[len(frac):])
	if !ok {
		return 0, false
	}
	n := w*100 + f
	return n, n >= 1 && n <= limit
}

// maxDigits bounds a decimal that is read: 15 digits hold every millisecond up to year 9999.
const maxDigits = 15

// digits reads 1 to maxDigits ASCII digits.
func digits(s string) (int64, bool) {
	if s == "" || len(s) > maxDigits {
		return 0, false
	}
	var n int64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int64(s[i]-'0')
	}
	return n, true
}

// stamp reads one of the three time forms as Unix milliseconds within 1970..9999.
func stamp(s string, endOfDay bool) (int64, bool) {
	ms, ok := digits(s)
	switch {
	case ok:
	case len(s) == len("2006-01-02"):
		ms, ok = dateMs(s)
		if ok && endOfDay {
			ms += msPerDay - 1
		}
	default:
		ms, ok = rfc3339Ms(s)
	}
	return ms, ok && ms >= 0 && ms <= maxISOMs
}

// numAt reads exactly n ASCII digits at s[at:].
func numAt(s string, at, n int) (int, bool) {
	if at+n > len(s) {
		return 0, false
	}
	v, ok := digits(s[at : at+n])
	return int(v), ok
}

// dateMs reads YYYY-MM-DD as the start of that UTC day; a day that does not exist is refused.
func dateMs(s string) (int64, bool) {
	y, ok1 := numAt(s, 0, 4)
	m, ok2 := numAt(s, 5, 2)
	d, ok3 := numAt(s, 8, 2)
	if !ok1 || !ok2 || !ok3 || s[4] != '-' || s[7] != '-' || y < 1 || m < 1 || m > 12 || d < 1 {
		return 0, false
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Day() != d { // the calendar moved it: no such day
		return 0, false
	}
	return t.UnixMilli(), true
}

// rfc3339Ms reads YYYY-MM-DDTHH:MM:SS[.fraction](Z|+HH:MM|-HH:MM) (RFC 3339 section 5.6: the
// offset is required, T and Z may be lower case, the fraction has one digit or more). A fraction
// is cut to milliseconds. Second 60 (a leap second) is refused: no range needs it as a bound.
func rfc3339Ms(s string) (int64, bool) {
	const head = len("2006-01-02T15:04:05")
	if len(s) < head+1 || (s[10] != 'T' && s[10] != 't') || s[13] != ':' || s[16] != ':' {
		return 0, false
	}
	day, ok := dateMs(s[:10])
	h, ok1 := numAt(s, 11, 2)
	mi, ok2 := numAt(s, 14, 2)
	sec, ok3 := numAt(s, 17, 2)
	if !ok || !ok1 || !ok2 || !ok3 || h > 23 || mi > 59 || sec > 59 {
		return 0, false
	}
	frac, rest, ok := fraction(s[head:])
	if !ok {
		return 0, false
	}
	off, ok := zoneOffsetMs(rest)
	if !ok {
		return 0, false
	}
	return day + int64(h)*60*msPerMinute + int64(mi)*msPerMinute + int64(sec)*1000 + frac - off, true
}

// fraction reads an optional ".digits" (one digit or more) and returns its milliseconds and the
// rest.
func fraction(s string) (ms int64, rest string, ok bool) {
	if s == "" || s[0] != '.' {
		return 0, s, true
	}
	end := 1
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 1 {
		return 0, "", false
	}
	ms, _ = digits((s[1:end] + "00")[:3])
	return ms, s[end:], true
}

// zoneOffsetMs reads "Z" or a numeric offset.
func zoneOffsetMs(s string) (int64, bool) {
	if s == "Z" || s == "z" {
		return 0, true
	}
	if len(s) != len("+00:00") || (s[0] != '+' && s[0] != '-') || s[3] != ':' {
		return 0, false
	}
	h, ok1 := numAt(s, 1, 2)
	m, ok2 := numAt(s, 4, 2)
	if !ok1 || !ok2 || h > 23 || m > 59 {
		return 0, false
	}
	off := (int64(h)*60 + int64(m)) * msPerMinute
	if s[0] == '-' {
		off = -off
	}
	return off, true
}

// maxCapDays bounds Cap's argument so its span cannot overflow.
const maxCapDays = 1_000_000

// Cap cuts the range to its last days days: the end stays, the start moves (REQ-CL-0143).
// A days value outside 1..maxCapDays cuts nothing.
func (r Range) Cap(days int64) Range {
	if days < 1 || days > maxCapDays {
		return r
	}
	span := days * msPerDay
	if r.End < math.MinInt64+span { // the cut start would be before every time
		return r
	}
	r.Start = max(r.Start, r.End-span)
	return r
}

// PingCapDays gives the day cap of the ping export: 31 without a session, 120 with one.
func PingCapDays(session bool) int64 {
	if session {
		return PingDaysSession
	}
	return PingDaysPublic
}
