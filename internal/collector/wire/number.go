package wire

import (
	"math"
	"strconv"
)

// The two conversions of a number text (rules number.int and number.real). The text is a JSON
// number, or the text form of a correction's value checked by isDecimalText; it is at most
// maxNumberBytes long.

const (
	expClamp     = 1_000_000 // an exponent beyond this changes nothing a 40-byte text can undo
	maxIntDigits = 19        // more significant digits cannot be an int64
)

// decimal is a number text in its parts.
type decimal struct {
	neg    bool
	digits []byte // the digits of the integer part followed by those of the fraction
	whole  int    // how many of them stand before the decimal point
	exp    int64  // the exponent, clamped
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// digitRun is the length of the run of digits at the start of t.
func digitRun(t []byte) int {
	n := 0
	for n < len(t) && isDigit(t[n]) {
		n++
	}
	return n
}

// splitDecimal takes a text of the form [+-]digits[.digits][(e|E)[+-]digits] apart. Nothing is
// copied: the integer digits and the fraction digits stay where they are and are read as one
// run through digitAt.
func splitDecimal(t []byte) (d decimal, frac []byte) {
	if len(t) > 0 && (t[0] == '-' || t[0] == '+') {
		d.neg = t[0] == '-'
		t = t[1:]
	}
	d.whole = digitRun(t)
	d.digits = t[:d.whole]
	t = t[d.whole:]
	if len(t) > 0 && t[0] == '.' {
		n := digitRun(t[1:])
		frac = t[1 : 1+n]
		t = t[1+n:]
	}
	if len(t) > 0 && (t[0] == 'e' || t[0] == 'E') {
		d.exp = clampedExp(t[1:])
	}
	return d, frac
}

// clampedExp reads [+-]digits, held within plus or minus expClamp.
func clampedExp(t []byte) int64 {
	neg := false
	if len(t) > 0 && (t[0] == '-' || t[0] == '+') {
		neg = t[0] == '-'
		t = t[1:]
	}
	var e int64
	for _, c := range t {
		if !isDigit(c) {
			break
		}
		if e < expClamp {
			e = e*10 + int64(c-'0')
		}
	}
	if e > expClamp {
		e = expClamp
	}
	if neg {
		return -e
	}
	return e
}

// cutToInt is the value of a number text cut toward zero, exactly (no floating point): ok is
// false when the whole part does not fit an int64.
func cutToInt(t []byte) (v int64, ok bool) {
	d, frac := splitDecimal(t)
	total := int64(len(d.digits) + len(frac))
	point := int64(d.whole) + d.exp // digits that stand before the point after the shift
	var u uint64
	sig := int64(0)
	for k := int64(0); k < point && k < total; k++ {
		c := digitAt(d.digits, frac, int(k))
		if u == 0 && c == '0' {
			continue
		}
		if sig++; sig > maxIntDigits {
			return 0, false
		}
		u = u*10 + uint64(c-'0')
	}
	if u != 0 && point > total { // zeros the exponent appends
		if sig += point - total; sig > maxIntDigits {
			return 0, false
		}
		for k := total; k < point; k++ {
			u *= 10
		}
	}
	if u > math.MaxInt64 {
		return 0, false
	}
	if d.neg {
		return -int64(u), true
	}
	return int64(u), true
}

// isWhole reports whether the value of a number text has no fraction: every digit that stands
// after the decimal point, once the exponent has moved it, is 0 (1.0, 1e0 and 10e-1 are whole;
// 1.9 and 1.0000000000000000000000001 are not).
func isWhole(t []byte) bool {
	d, frac := splitDecimal(t)
	total := int64(len(d.digits) + len(frac))
	for k := max(int64(d.whole)+d.exp, 0); k < total; k++ {
		if digitAt(d.digits, frac, int(k)) != '0' {
			return false
		}
	}
	return true
}

// digitAt is digit k of the integer digits followed by the fraction digits.
func digitAt(whole, frac []byte, k int) byte {
	if k < len(whole) {
		return whole[k]
	}
	return frac[k-len(whole)]
}

// realOf is the IEEE 754 double nearest to a number text (ties to even); ok is false when the
// value is beyond the largest double. A value too small for a double reads as 0.
func realOf(t []byte) (float64, bool) {
	v, err := strconv.ParseFloat(string(t), 64)
	if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, false
	}
	if v == 0 {
		return 0, true // no negative zero
	}
	return v, true
}

// isDecimalText is the text form of a number in corrections[].value (rule correction.text):
// [+-]digits[.digits][(e|E)[+-]digits], 1 to maxNumberBytes bytes, nothing else.
func isDecimalText(t []byte) bool {
	if len(t) == 0 || len(t) > maxNumberBytes {
		return false
	}
	if t[0] == '-' || t[0] == '+' {
		t = t[1:]
	}
	n := digitRun(t)
	if n == 0 {
		return false
	}
	t = t[n:]
	if len(t) > 0 && t[0] == '.' {
		if n = digitRun(t[1:]); n == 0 {
			return false
		}
		t = t[1+n:]
	}
	if len(t) == 0 {
		return true
	}
	return isExponent(t)
}

// isExponent: (e|E)[+-]digits and nothing after it.
func isExponent(t []byte) bool {
	if t[0] != 'e' && t[0] != 'E' {
		return false
	}
	t = t[1:]
	if len(t) > 0 && (t[0] == '-' || t[0] == '+') {
		t = t[1:]
	}
	n := digitRun(t)
	return n > 0 && n == len(t)
}
