package export

import (
	"math"
	"strconv"
	"time"

	"nmb/internal/report/figures/dec"
)

// Num is a number or time cell. Only the formatters below make one, so it holds digits, at most
// one '.', a leading '-' only for a negative stored number, or the fixed form of an ISO time:
// never text from outside, and nothing that needs quoting.
// The zero Num is the empty cell of a value that was not measured.
//
// The text lies in the value itself (no allocation per cell: a 120 day ping export has 11
// million number cells); only a float longer than numInline bytes is kept as a string.
type Num struct {
	buf  [numInline]byte
	n    int
	long string
}

// numInline holds every integer (20 bytes), fixed decimal (22) and ISO time (29).
const numInline = 32

// String gives the cell's text.
func (n Num) String() string {
	if n.long != "" {
		return n.long
	}
	return string(n.buf[:n.n])
}

// appendTo appends the cell's text to dst.
func (n *Num) appendTo(dst []byte) []byte {
	if n.long != "" {
		return append(dst, n.long...)
	}
	return append(dst, n.buf[:n.n]...)
}

// Int formats a stored integer.
func Int(v int64) Num {
	var n Num
	n.n = len(strconv.AppendInt(n.buf[:0], v, 10))
	return n
}

// OptInt formats a stored integer; nil is empty.
func OptInt(v *int64) Num {
	if v == nil {
		return Num{}
	}
	return Int(*v)
}

// fixed formats units / 10^places with exactly places decimals (1 to maxPercentPlaces).
func fixed(units uint64, places int) Num {
	var n Num
	var digits [20]byte
	d := strconv.AppendUint(digits[:0], units, 10)
	b := n.buf[:0]
	for i := len(d); i <= places; i++ { // at least one digit before the point
		b = append(b, '0')
	}
	b = append(b, d...)
	point := len(b) - places
	b = append(b, 0)
	copy(b[point+1:], b[point:])
	b[point] = '.'
	n.n = len(b)
	return n
}

// Units of the fixed-point cells (RT-EXP-1 D8: integers only, one rounding, half away from zero;
// KF-0414). Python rounded binary floats half to even.
const (
	usPerCentiMs    = 10     // microseconds per 0.01 ms
	bpsPerCentiMbps = 10_000 // bit/s per 0.01 Mbit/s
	msPerDeciSecond = 100    // milliseconds per 0.1 s
)

// scaled formats v/div rounded half up with places decimals; nil or a negative value (no such
// measurement exists) is empty.
func scaled(v *int64, div uint64, places int) Num {
	if v == nil || *v < 0 {
		return Num{}
	}
	u := uint64(*v) // non-negative: at most 2^63-1, so adding the half cannot overflow
	return fixed((u+div/2)/div, places)
}

// MsFromUs formats microseconds as milliseconds with 2 decimals.
func MsFromUs(us *int64) Num { return scaled(us, usPerCentiMs, 2) }

// MbpsFromBps formats bit/s as Mbit/s with 2 decimals.
func MbpsFromBps(bps *int64) Num { return scaled(bps, bpsPerCentiMbps, 2) }

// SecondsFromMs formats milliseconds as seconds with 1 decimal.
func SecondsFromMs(ms *int64) Num { return scaled(ms, msPerDeciSecond, 1) }

// maxPercentPlaces bounds the decimals of a percentage (the exports use 1 and 2).
const maxPercentPlaces = 4

// Percent formats 100*num/den with places decimals (1 to maxPercentPlaces), rounded once on the
// exact ratio; empty when den is not positive, num is negative, places is out of its bounds or
// the result does not fit.
func Percent(num, den int64, places uint8) Num {
	if num < 0 || den <= 0 || places < 1 || places > maxPercentPlaces {
		return Num{}
	}
	f, ok := dec.Ratio(uint64(num), uint64(den), 100, places)
	if !ok {
		return Num{}
	}
	return fixed(f.Units, int(places))
}

// Float formats a stored float (loss, loaded latency, bufferbloat delta) in its shortest form
// that reads back, without exponent and without a negative zero; nil, NaN and infinity are empty.
func Float(v *float64) Num {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return Num{}
	}
	x := *v
	if x == 0 {
		x = 0 // a negative zero would format as "-0"
	}
	var n Num
	if b := strconv.AppendFloat(n.buf[:0], x, 'f', -1, 64); len(b) <= numInline {
		n.n = len(b) // b is n.buf: it fitted
	} else {
		n.long = string(b)
	}
	return n
}

// Bounds of a time that has an ISO form: years 0001 to 9999 (Python's datetime range).
const (
	minISOMs = -62_135_596_800_000 // 0001-01-01T00:00:00Z
	maxISOMs = 253_402_300_799_999 // 9999-12-31T23:59:59.999Z
)

// ZoneName is the content of every time_zone column (REQ-RM-1154, KF-0035).
const ZoneName = "UTC"

const isoZone = "+00:00"

// ISOTime formats Unix milliseconds as UTC with its zone: "2026-11-09T11:16:00+00:00", and with
// exactly three fraction digits when the milliseconds are not 0 ("...:00.123+00:00"; brief R-02
// question 2). A time outside years 0001-9999 has no ISO form and is empty; the row's
// millisecond column still carries it.
func ISOTime(ms int64) Num {
	if ms < minISOMs || ms > maxISOMs {
		return Num{}
	}
	t := time.UnixMilli(ms).UTC()
	y, mo, d := t.Date()
	h, mi, sec := t.Clock()
	var n Num
	b := n.buf[:0]
	b = append2(append2(b, y/100), y%100)
	b = append2(append(b, '-'), int(mo))
	b = append2(append(b, '-'), d)
	b = append2(append(b, 'T'), h)
	b = append2(append(b, ':'), mi)
	b = append2(append(b, ':'), sec)
	if frac := t.Nanosecond() / int(time.Millisecond); frac != 0 {
		b = append2(append(b, '.', digit(frac/100)), frac%100)
	}
	n.n = len(append(b, isoZone...))
	return n
}

// append2 appends v (0 to 99) as two digits.
func append2(b []byte, v int) []byte { return append(b, digit(v/10), digit(v)) }

// digit gives the last decimal digit of a non-negative v.
func digit(v int) byte { return "0123456789"[uint(v)%10] }

// OptISOTime is ISOTime for a stored time that may be unknown.
func OptISOTime(ms *int64) Num {
	if ms == nil {
		return Num{}
	}
	return ISOTime(*ms)
}
