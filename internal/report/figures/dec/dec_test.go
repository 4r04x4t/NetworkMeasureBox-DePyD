package dec

import (
	"math"
	"math/big"
	"testing"
)

// KF-0414 / F-05 Q3: half away from zero on the exact value, one rounding, no negative zero.
func TestKF0414_Rounding(t *testing.T) {
	cases := []struct {
		name          string
		num, den, mul uint64
		places        uint8
		want          string
	}{
		{"2675 us -> 2.68 ms (Python: 2.67)", 2675, 1000, 1, 2, "2.68"},
		{"mean 0.125 -> 0.13", 1, 8, 1, 2, "0.13"},
		{"zero", 0, 7, 1, 2, "0.00"},
		{"just below half", 2674999, 1000000, 1, 2, "2.67"},
		{"percent one decimal", 1, 3, 100, 1, "33.3"},
		{"percent half", 1, 16, 100, 1, "6.3"},
		{"no decimals", 5, 2, 1, 0, "3"},
	}
	for _, c := range cases {
		f, ok := Ratio(c.num, c.den, c.mul, c.places)
		if !ok || f.String() != c.want {
			t.Errorf("%s: got %q ok=%v, want %q", c.name, f.String(), ok, c.want)
		}
	}
	if _, ok := Ratio(1, 0, 1, 2); ok {
		t.Error("division by zero must not be ok")
	}
}

func TestKF0414_FromFloat(t *testing.T) {
	cases := []struct {
		x      float64
		shift  int
		places uint8
		want   string
	}{
		{2675, 3, 2, "2.68"},
		{0.125, 0, 2, "0.13"},
		{2.675, 0, 2, "2.68"}, // shortest form "2.675"; the binary value is 2.67499...
		{0, 0, 2, "0.00"},
		{math.Copysign(0, -1), 0, 2, "0.00"},
		{12345678, 6, 2, "12.35"},
		{0.004, 0, 2, "0.00"},
		{0.005, 0, 2, "0.01"},
		{1e-9, 0, 2, "0.00"},
		{99999.995, 0, 2, "100000.00"},
	}
	for _, c := range cases {
		f, ok := FromFloat(c.x, c.shift, c.places)
		if !ok || f.String() != c.want {
			t.Errorf("FromFloat(%v,%d,%d) = %q ok=%v, want %q", c.x, c.shift, c.places, f.String(), ok, c.want)
		}
	}
	for _, x := range []float64{math.NaN(), math.Inf(1), -1} {
		if _, ok := FromFloat(x, 0, 2); ok {
			t.Errorf("FromFloat(%v) must not be ok", x)
		}
	}
}

func TestRatio128AndSum(t *testing.T) {
	var s Sum
	s.Add(math.MaxUint64)
	s.Add(3) // 2^64 + 2
	f, ok := Ratio128(s.Hi, s.Lo, 4, 1, 0)
	if !ok || f.String() != "4611686018427387905" { // 4611686018427387904.5 rounded up
		t.Fatalf("got %s ok=%v", f, ok)
	}
	if _, ok := Ratio128(1, 0, 1, 1, 0); ok {
		t.Fatal("quotient above 64 bits must not be ok")
	}
	if b, _ := f.MarshalJSON(); string(b) != "4611686018427387905" {
		t.Fatal(string(b))
	}
}

// FuzzDecRound checks MulDivRound against math/big.
func FuzzDecRound(f *testing.F) {
	f.Add(uint64(2675), uint64(1), uint64(10))
	f.Add(uint64(math.MaxUint64), uint64(math.MaxUint64), uint64(math.MaxUint64))
	f.Fuzz(func(t *testing.T, a, b, c uint64) {
		got, ok := MulDivRound(a, b, c)
		if c == 0 {
			if ok {
				t.Fatal("c == 0 ok")
			}
			return
		}
		p := new(big.Int).Mul(new(big.Int).SetUint64(a), new(big.Int).SetUint64(b))
		cc := new(big.Int).SetUint64(c)
		q, r := new(big.Int).QuoRem(p, cc, new(big.Int))
		if new(big.Int).Lsh(r, 1).Cmp(cc) >= 0 {
			q.Add(q, big.NewInt(1))
		}
		if !q.IsUint64() {
			if ok {
				t.Fatalf("overflow reported ok: %d", got)
			}
			return
		}
		if !ok || got != q.Uint64() {
			t.Fatalf("%d*%d/%d = %d ok=%v, want %s", a, b, c, got, ok, q)
		}
	})
}
