// Package dec holds the exact decimal figures of the report (brief R-01 2.4, 4.1; F-05 Q3,
// KF-0414): a value is rounded once, half away from zero, on its exact value, to a fixed number
// of places, and never shows a negative zero. Means and shares are ratios of integers computed
// with 128-bit intermediates (math/bits), so they are the same on 32-bit and 64-bit builds.
package dec

import (
	"math"
	"math/bits"
	"strconv"
	"strings"
)

// Fixed is a decimal: Units / 10^Places. It is never negative in the report (every figure is a
// count, a time, a speed or a share).
type Fixed struct {
	Units  uint64
	Places uint8
}

// String formats the value with exactly Places decimals ("2.68", "0.13", "100.0").
func (f Fixed) String() string {
	s := strconv.FormatUint(f.Units, 10)
	p := int(f.Places)
	if p == 0 {
		return s
	}
	if len(s) <= p {
		s = strings.Repeat("0", p-len(s)+1) + s
	}
	return s[:len(s)-p] + "." + s[len(s)-p:]
}

// MarshalJSON writes the value as a JSON number with its fixed decimals.
func (f Fixed) MarshalJSON() ([]byte, error) { return []byte(f.String()), nil }

// Pow10 returns 10^n for n <= 19.
func Pow10(n int) uint64 {
	p := uint64(1)
	for range n {
		p *= 10
	}
	return p
}

// MulDivRound returns a*b/c rounded half up (half away from zero for non-negative values),
// computed exactly with a 128-bit product. ok is false when c is 0 or the result does not fit
// in 64 bits.
func MulDivRound(a, b, c uint64) (q uint64, ok bool) {
	if c == 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(a, b)
	return Div128Round(hi, lo, c)
}

// Div128Round returns (hi*2^64 + lo) / c rounded half up; ok is false when c is 0 or the
// quotient does not fit in 64 bits.
func Div128Round(hi, lo, c uint64) (uint64, bool) {
	if c == 0 || hi >= c {
		return 0, false
	}
	q, r := bits.Div64(hi, lo, c)
	// round up when r >= c - r, i.e. 2r >= c (no overflow: r < c).
	if r >= c-r {
		if q == math.MaxUint64 {
			return 0, false
		}
		q++
	}
	return q, true
}

// Ratio returns num*scale/den rounded half up as a Fixed with the given places, where scale is
// mult*10^places (mult turns the ratio into the unit: 100 for a percentage).
func Ratio(num, den, mult uint64, places uint8) (Fixed, bool) {
	scale, ok := mul(mult, Pow10(int(places)))
	if !ok {
		return Fixed{}, false
	}
	q, ok := MulDivRound(num, scale, den)
	return Fixed{Units: q, Places: places}, ok
}

// Ratio128 is Ratio for a 128-bit numerator (hi, lo): (hi:lo)*scale/den. ok is false when an
// intermediate value does not fit.
func Ratio128(hi, lo, den, mult uint64, places uint8) (Fixed, bool) {
	scale, ok := mul(mult, Pow10(int(places)))
	if !ok || den == 0 {
		return Fixed{}, false
	}
	// (hi*2^64 + lo) * scale = hi*scale*2^64 + lo*scale
	h1, l1 := bits.Mul64(lo, scale)
	h2, l2 := bits.Mul64(hi, scale)
	if h2 != 0 {
		return Fixed{}, false
	}
	top, carry := bits.Add64(h1, l2, 0)
	if carry != 0 {
		return Fixed{}, false
	}
	q, ok := Div128Round(top, l1, den)
	return Fixed{Units: q, Places: places}, ok
}

func mul(a, b uint64) (uint64, bool) {
	hi, lo := bits.Mul64(a, b)
	return lo, hi == 0
}

// Sum is an unsigned 128-bit sum of non-negative values.
type Sum struct{ Hi, Lo uint64 }

// Add adds v to the sum.
func (s *Sum) Add(v uint64) {
	var c uint64
	s.Lo, c = bits.Add64(s.Lo, v, 0)
	s.Hi += c
}

// FromFloat rounds a non-negative float x, read as x / 10^shift, to places decimals, half away
// from zero on the shortest decimal form of x (the stddev rule of brief 4.1: strconv's shortest
// round-trip form, then one decimal rounding). ok is false for NaN, infinity, a negative value or
// a value that does not fit.
func FromFloat(x float64, shift int, places uint8) (Fixed, bool) {
	if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 {
		return Fixed{}, false
	}
	if x == 0 {
		x = 0 // a negative zero formats as "-0"
	}
	s := strconv.FormatFloat(x, 'f', -1, 64)
	intPart, frac, _ := strings.Cut(s, ".")
	digits := intPart + frac
	point := len(intPart) - shift // position of the decimal point in digits
	return roundDigits(digits, point, places)
}

// roundDigits rounds the decimal number given by its digits and the position of its point to
// places decimals, half up.
func roundDigits(digits string, point int, places uint8) (Fixed, bool) {
	keep := point + int(places) // how many leading digits stay
	if keep < 0 {
		return Fixed{Places: places}, true
	}
	for len(digits) < keep {
		digits += "0"
	}
	var q uint64
	for i := range keep {
		var ok bool
		if q, ok = mulAdd(q, uint64(digits[i]-'0')); !ok {
			return Fixed{}, false
		}
	}
	if keep < len(digits) && digits[keep] >= '5' {
		if q == math.MaxUint64 {
			return Fixed{}, false
		}
		q++
	}
	return Fixed{Units: q, Places: places}, true
}

// U64 returns a stored count, time or speed as unsigned; a negative value (refused by the
// callers' row checks) is 0.
func U64(v int64) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}

func mulAdd(q, d uint64) (uint64, bool) {
	q, ok := mul(q, 10)
	if !ok || q > math.MaxUint64-d {
		return 0, false
	}
	return q + d, true
}
