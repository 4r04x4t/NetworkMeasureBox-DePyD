package migrate

import (
	"bufio"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func vectorDir() string { return filepath.Join("..", "..", "..", "spec", "vectors", "db") }

// T-MIG-8 (C02-R07): PyRepr and Round2 equal Python's repr(x) and repr(round(x, 2)) on the golden
// corpus, which includes 0.0, -0.0, 22.5, 2.675, 1e-5, 1e-4, 1e15 and 1e16.
func TestPyReprGolden(t *testing.T) {
	f, err := os.Open(filepath.Join(vectorDir(), "pyfloat.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) != 3 {
			t.Fatalf("bad line %q", line)
		}
		x, err := strconv.ParseFloat(parts[0], 64)
		if err != nil {
			t.Fatalf("hex %q: %v", parts[0], err)
		}
		if got := PyRepr(x); got != parts[1] {
			t.Errorf("PyRepr(%s) = %q, want %q", parts[0], got, parts[1])
		}
		if got := PyRepr(Round2(x)); got != parts[2] {
			t.Errorf("round(%s, 2) = %q, want %q", parts[0], got, parts[2])
		}
		n++
	}
	if n < 90 {
		t.Fatalf("only %d golden lines", n)
	}
}

func TestPyReprSpecial(t *testing.T) {
	for in, want := range map[float64]string{math.Inf(1): "inf", math.Inf(-1): "-inf", 1e22: "1e+22",
		1.5e-7: "1.5e-07", 1e100: "1e+100"} {
		if got := PyRepr(in); got != want {
			t.Errorf("PyRepr(%v) = %q, want %q", in, got, want)
		}
	}
	if PyRepr(math.NaN()) != "nan" {
		t.Error("nan")
	}
	// 2.675 is 2.67499999... in binary: Python gives 2.67; math.Round(x*100)/100 gives 2.68.
	if Round2(2.675) != 2.67 || math.Round(2.675*100)/100 == 2.67 {
		t.Error("Round2(2.675)")
	}
}

func FuzzPyRepr(f *testing.F) {
	for _, s := range []float64{0, 22.5, 2.675, 1e-5, 1e16, -1e-300} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, x float64) {
		s := PyRepr(x)
		if math.IsNaN(x) {
			return
		}
		back, err := strconv.ParseFloat(s, 64)
		if err != nil || back != x || math.Signbit(back) != math.Signbit(x) {
			t.Fatalf("PyRepr(%v) = %q does not round-trip", x, s)
		}
		if !math.IsInf(x, 0) && !strings.ContainsAny(s, ".e") {
			t.Fatalf("PyRepr(%v) = %q has neither point nor exponent", x, s)
		}
	})
}
