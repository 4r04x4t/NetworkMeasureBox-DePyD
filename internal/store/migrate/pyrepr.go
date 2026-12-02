package migrate

import (
	"math"
	"strconv"
	"strings"
)

// Python's repr of a float (float_repr_style "short", Python/pystrtod.c format 'r') uses the
// shortest digits that round-trip and switches to exponent form when the decimal point position
// decpt (value = 0.d1d2... x 10^decpt) is below -3 or above 16.
const (
	reprMinDecpt = -3
	reprMaxDecpt = 16
)

// PyRepr formats f exactly as Python 3's str(float) / repr(float) (brief C-02 2.10, C02-R07).
func PyRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	sign := ""
	if math.Signbit(f) {
		sign, f = "-", -f
	}
	if f == 0 {
		return sign + "0.0"
	}
	digits, decpt := shortest(f)
	if decpt < reprMinDecpt || decpt > reprMaxDecpt {
		return sign + expForm(digits, decpt)
	}
	return sign + fixedForm(digits, decpt)
}

// shortest returns the shortest round-trip digits of f > 0 and the decimal point position.
func shortest(f float64) (string, int) {
	e := strconv.FormatFloat(f, 'e', -1, 64) // "d.ddde±XX"
	mant, exp, _ := strings.Cut(e, "e")
	x, _ := strconv.Atoi(exp) // FormatFloat always writes a valid exponent
	return strings.Replace(mant, ".", "", 1), x + 1
}

func fixedForm(digits string, decpt int) string {
	switch {
	case decpt <= 0:
		return "0." + strings.Repeat("0", -decpt) + digits
	case decpt >= len(digits):
		return digits + strings.Repeat("0", decpt-len(digits)) + ".0"
	}
	return digits[:decpt] + "." + digits[decpt:]
}

func expForm(digits string, decpt int) string {
	m := digits[:1]
	if len(digits) > 1 {
		m += "." + digits[1:]
	}
	x := decpt - 1
	sign := "+"
	if x < 0 {
		sign, x = "-", -x
	}
	xs := strconv.Itoa(x)
	if len(xs) < 2 {
		xs = "0" + xs
	}
	return m + "e" + sign + xs
}

// Round2 is Python's round(x, 2): correctly rounded on the exact binary value, half to even,
// which strconv's 'f' formatting also is (never math.Round(x*100)/100; brief 2.10).
func Round2(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	r, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 2, 64), 64) // own output always parses
	return r
}
