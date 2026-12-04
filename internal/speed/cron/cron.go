// Package cron is the general build's five-field cron schedule of the speed tests (package
// AUTO, owner 2026-12-04: Python's "Measurement Automation" schedule, speed/scheduler.py@ad3758c).
// Minute resolution, the box's local zone. It is pure: no clock, no goroutine, no file.
//
// Fields: minute (0-59), hour (0-23), day of month (1-31), month (1-12), day of week (0-7, 0 and
// 7 Sunday). Items: "*", "a", "a-b", each with an optional "/n", separated by ",". As Vixie cron,
// when both day fields are restricted a day matches either. Python's six-field second schedules
// and word shorthands are not taken (the migration converts the words; config/value.validCron).
//
// Clock rules (DST): a tick is a local wall minute. A minute that does not exist (spring forward)
// has no tick; a minute that exists twice (fall back) ticks once, at its first instant.
package cron

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// MaxLen bounds an expression.
const MaxLen = 128

// searchYears bounds the search for the next tick: "0 0 29 2 *" ticks once in four years; a
// day that never comes ("0 0 31 2 *") has no next tick.
const searchYears = 5

// ErrSyntax is the refusal of an expression.
var ErrSyntax = errors.New("cron: not a five-field expression")

// Spec is a parsed expression: a bit per allowed value of each field.
type Spec struct {
	minute, hour, dom, month, dow uint64
	domAny, dowAny                bool
}

type bounds struct{ lo, hi int }

func fieldBounds() [5]bounds {
	return [5]bounds{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
}

// Parse reads an expression.
func Parse(expr string) (Spec, error) {
	if len(expr) > MaxLen {
		return Spec{}, ErrSyntax
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return Spec{}, ErrSyntax
	}
	var bits [5]uint64
	for i, f := range fields {
		b, err := parseField(f, fieldBounds()[i])
		if err != nil {
			return Spec{}, err
		}
		bits[i] = b
	}
	if bits[4]&(1<<7) != 0 { // 7 is Sunday
		bits[4] |= 1
	}
	return Spec{minute: bits[0], hour: bits[1], dom: bits[2], month: bits[3], dow: bits[4] &^ (1 << 7),
		domAny: fields[2] == "*", dowAny: fields[4] == "*"}, nil
}

func parseField(f string, b bounds) (uint64, error) {
	var bits uint64
	for _, item := range strings.Split(f, ",") {
		lo, hi, step, err := parseItem(item, b)
		if err != nil {
			return 0, err
		}
		for v := lo; v <= hi; v += step {
			bits |= 1 << uint(v) // #nosec G115 -- 0..59
		}
	}
	return bits, nil
}

// parseItem is "*", "a" or "a-b", each with an optional "/n" (n >= 1); "a/n" runs from a to the
// field's top, as Vixie cron.
func parseItem(item string, b bounds) (lo, hi, step int, err error) {
	base, stepText, hasStep := strings.Cut(item, "/")
	step = 1
	if hasStep {
		if step, err = number(stepText, 1, b.hi); err != nil {
			return 0, 0, 0, err
		}
	}
	if base == "*" {
		return b.lo, b.hi, step, nil
	}
	a, z, isRange := strings.Cut(base, "-")
	if lo, err = number(a, b.lo, b.hi); err != nil {
		return 0, 0, 0, err
	}
	switch {
	case isRange:
		if hi, err = number(z, lo, b.hi); err != nil {
			return 0, 0, 0, err
		}
	case hasStep:
		hi = b.hi
	default:
		hi = lo
	}
	return lo, hi, step, nil
}

func number(s string, lo, hi int) (int, error) {
	if s == "" || len(s) > 2 || strings.Trim(s, "0123456789") != "" {
		return 0, ErrSyntax
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return 0, ErrSyntax
	}
	return n, nil
}

func has(bits uint64, v int) bool { return bits&(1<<uint(v)) != 0 } // #nosec G115 -- 0..59

// dayOK is the day rule: both day fields restricted is either; one restricted is that one.
func (s Spec) dayOK(t time.Time) bool {
	d, w := has(s.dom, t.Day()), has(s.dow, int(t.Weekday()))
	switch {
	case s.domAny && s.dowAny:
		return true
	case s.domAny:
		return w
	case s.dowAny:
		return d
	}
	return d || w
}

// Next is the first tick strictly after the instant after, in loc; false when none comes within
// searchYears. A local wall minute that already passed at after (the second pass of a repeated
// hour) is not a tick again.
func (s Spec) Next(after time.Time, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	from := after.In(loc)
	wallFrom := wallMinute(from)
	t := from.Truncate(time.Minute).Add(time.Minute)
	end := from.AddDate(searchYears, 0, 0)
	for t.Before(end) {
		lt := t.In(loc)
		switch {
		case !has(s.month, int(lt.Month())) || !s.dayOK(lt):
			t = nextDay(lt, loc)
		case !has(s.hour, lt.Hour()):
			t = lt.Truncate(time.Minute).Add(time.Duration(60-lt.Minute()) * time.Minute)
		case !has(s.minute, lt.Minute()) || wallMinute(lt) <= wallFrom:
			t = lt.Add(time.Minute)
		default:
			return lt, true
		}
	}
	return time.Time{}, false
}

// nextDay is the first instant of the next local day (time.Date normalises a missing midnight).
func nextDay(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.Date()
	n := time.Date(y, m, d+1, 0, 0, 0, 0, loc)
	if !n.After(t) { // a zone whose day repeats its midnight: move on by the clock
		return t.Add(time.Hour)
	}
	return n
}

// wallMinute is the local wall reading as minutes since the year 0, for "already passed".
func wallMinute(t time.Time) int64 {
	y, m, d := t.Date()
	days := time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400
	return days*1440 + int64(t.Hour()*60+t.Minute())
}

// ShortestGap is the shortest time between two ticks within the week after from (Python's
// shortest_gap_seconds, the Ookla warning); false when fewer than two ticks come.
func (s Spec) ShortestGap(from time.Time, loc *time.Location) (time.Duration, bool) {
	const maxTicks = 2048
	end := from.Add(7 * 24 * time.Hour)
	prev, ok := s.Next(from, loc)
	var gap time.Duration
	found := false
	for i := 0; ok && i < maxTicks; i++ {
		next, more := s.Next(prev, loc)
		if !more || next.After(end) {
			break
		}
		if d := next.Sub(prev); !found || d < gap {
			gap, found = d, true
		}
		prev = next
	}
	return gap, found
}
