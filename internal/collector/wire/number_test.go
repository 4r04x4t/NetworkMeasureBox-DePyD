package wire

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"testing"
)

// T-COL-01 (number forms): the exact cut toward zero and the real conversion.

func TestCutToInt(t *testing.T) {
	cases := []struct {
		text string
		want int64
		ok   bool
	}{
		{"0", 0, true}, {"-0", 0, true}, {"7", 7, true}, {"-7", -7, true}, {"11000.5", 11000, true}, {"-11000.5", -11000, true},
		{"0.9", 0, true}, {"-0.9", 0, true}, {"1e3", 1000, true}, {"1E3", 1000, true}, {"1e+3", 1000, true}, {"1.5e3", 1500, true},
		{"12345678e-3", 12345, true}, {"12345678e-8", 0, true}, {"12345678e-9", 0, true}, {"0e99", 0, true}, {"0.000e99", 0, true},
		{"9007199254740991.9", 9007199254740991, true}, {"9007199254740992", 9007199254740992, true},
		{"9223372036854775807", math.MaxInt64, true}, {"9223372036854775808", 0, false}, {"-9223372036854775807", -math.MaxInt64, true},
		{"922337203685477580.7e1", math.MaxInt64, true}, {"92233720368547758.08e2", 0, false},
		{"1e18", 1000000000000000000, true}, {"1e19", 0, false}, {"0.1e19", 1000000000000000000, true}, {"0.1e20", 0, false},
		{"1e999999999999999999999999999999999999", 0, false}, {"1e-999999999999999999999999999999999999", 0, true},
		{"0e999999999999999999999999999999999999", 0, true}, {"0.00000000000000000000000001e26", 1, true},
		{"0.00000000000000000000000001e45", 0, false}, {"0.0000000000000000000000000100e45", 0, false},
		{"0.00000000000000000000000001e44", 1000000000000000000, true}, {"1.000000000000000000000000000000000000", 1, true},
		{"10000000000000000000000000000000000000e-37", 1, true}, {"+5", 5, true}, {"007", 7, true}, {"007.9e1", 79, true},
	}
	for _, c := range cases {
		got, ok := cutToInt([]byte(c.text))
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("cutToInt(%q) = %d, %v; want %d, %v", c.text, got, ok, c.want, c.ok)
		}
	}
}

// bigCut is the same value by arbitrary-precision arithmetic: the oracle of the fuzz target.
func bigCut(text string) (int64, bool) {
	r, ok := new(big.Rat).SetString(text)
	if !ok {
		return 0, false
	}
	q := new(big.Int).Quo(r.Num(), r.Denom()) // Quo truncates toward zero
	if !q.IsInt64() {
		return 0, false
	}
	if v := q.Int64(); v != math.MinInt64 {
		return v, true
	}
	return 0, false
}

func TestCutToIntAgainstBigNumbers(t *testing.T) {
	mantissas := []string{"0", "1", "9", "10", "123456789", "9223372036854775807", "9223372036854775808", "0.5", "0.999", "1.5", "99.99",
		"922337203685477580.7", "0.0000001", "123.456789"}
	for _, m := range mantissas {
		for exp := -25; exp <= 25; exp++ {
			againstBig(t, m+"e"+strconv.Itoa(exp))
			againstBig(t, "-"+m+"e"+strconv.Itoa(exp))
		}
	}
}

func againstBig(t *testing.T, text string) {
	t.Helper()
	want, wantOK := bigCut(text)
	got, ok := cutToInt([]byte(text))
	if ok != wantOK || (ok && got != want) {
		t.Errorf("cutToInt(%q) = %d, %v; exact arithmetic gives %d, %v", text, got, ok, want, wantOK)
	}
}

func TestRealOf(t *testing.T) {
	cases := []struct {
		text string
		want float64
		ok   bool
	}{
		{"0", 0, true}, {"-0", 0, true}, {"-0.0e-0", 0, true}, {"12.5", 12.5, true}, {"1e-05", 0.00001, true}, {"+5", 5, true},
		{"1.7976931348623157e308", math.MaxFloat64, true}, {"1e309", 0, false}, {"-1e309", 0, false}, {"1e-400", 0, true},
		{"4.9e-324", 5e-324, true}, {"0.1", 0.1, true}, {"100.00000000000000000000000000000000001", 100, true},
		{"9007199254740993", 9007199254740992, true}, // a tie goes to even
	}
	for _, c := range cases {
		got, ok := realOf([]byte(c.text))
		if ok != c.ok || got != c.want {
			t.Errorf("realOf(%q) = %v, %v; want %v, %v", c.text, got, ok, c.want, c.ok)
		}
		if ok && got == 0 && math.Signbit(got) {
			t.Errorf("realOf(%q) is a negative zero", c.text)
		}
	}
}

func TestIsDecimalText(t *testing.T) {
	yes := []string{"0", "11.0", "+5", "-5", "007.50", "1e5", "1E5", "1e-05", "1.5e+10", "-0.0", strings.Repeat("1", 40)}
	no := []string{"", " 5", "5 ", "+", "-", ".5", "5.", "1e", "1e+", "1e5.0", "nan", "NaN", "inf", "Infinity", "-Infinity", "0x10", "1_0",
		"1,5", "5\n", "١", "1e5e5", "--5", "+-5", "1..5", strings.Repeat("1", 41), "5\x00"}
	for _, s := range yes {
		if !isDecimalText([]byte(s)) {
			t.Errorf("isDecimalText(%q) is false", s)
		}
	}
	for _, s := range no {
		if isDecimalText([]byte(s)) {
			t.Errorf("isDecimalText(%q) is true", s)
		}
	}
}

// FuzzDecimal: on every text of the correction form the cut equals exact arithmetic, and the
// real conversion equals the standard library's on the same text; no text makes either panic.
func FuzzDecimal(f *testing.F) {
	for _, s := range []string{"0", "11.0", "-0.5", "9007199254740991.9", "1e-05", "922337203685477580.7e1", "1e999999999", "0.0001e4", "+7", "nan", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		b := []byte(s)
		if !isDecimalText(b) {
			return
		}
		got, ok := cutToInt(b)
		if exp := strings.IndexAny(s, "eE"); exp < 0 || len(s)-exp < 6 { // keep the oracle's work bounded
			want, wantOK := bigCut(s)
			if ok != wantOK || (ok && got != want) {
				t.Fatalf("cutToInt(%q) = %d, %v; exact arithmetic gives %d, %v", s, got, ok, want, wantOK)
			}
		}
		x, rok := realOf(b)
		ref, err := strconv.ParseFloat(s, 64)
		if rok != (err == nil) || (rok && x != ref) || math.IsInf(x, 0) || math.IsNaN(x) {
			t.Fatalf("realOf(%q) = %v, %v; ParseFloat gives %v, %v", s, x, rok, ref, err)
		}
	})
}
