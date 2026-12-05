//go:build !router

package rmbt

import (
	"math"
	"testing"
)

// T-08-05 (REQ-RM-0063, F-M08-03): the specification's R = Σ b_k(t*)/t* with interpolation, against
// vectors worked by hand from the formula (the same as rmbtws' calculateOverallSpeedFromMultipleThreads
// gives for them), and Σ/max of the old clients differs on unequal threads.
func TestRateVectors(t *testing.T) {
	cases := []struct {
		name    string
		threads [][]Record
		bytes   uint64
		tstar   int64
	}{
		{"equal", [][]Record{{{1e9, 1000}, {2e9, 2000}}, {{1e9, 1000}, {2e9, 2000}}}, 4000, 2e9},
		{"one short", [][]Record{{{1e9, 1000}, {2e9, 2000}}, {{1e9, 500}}}, 1500, 1e9},
		{"interpolated", [][]Record{{{1e9, 1000}, {3e9, 3000}}, {{2e9, 400}}}, 2400, 2e9},
		{"from zero", [][]Record{{{4e9, 4000}}, {{1e9, 100}, {2e9, 300}}}, 2300, 2e9},
		{"empty thread", [][]Record{{{1e9, 1000}}, nil}, 1000, 1e9},
	}
	for _, c := range cases {
		b, ts, ok := Rate(c.threads)
		if !ok || b != c.bytes || ts != c.tstar {
			t.Errorf("%s: %d %d %v", c.name, b, ts, ok)
		}
	}
	// Σ bytes / max time of the old clients: 3000/2 s on "one short" = 12 kbit/s, the formula 12 kbit/s at
	// 1 s: 1500 B → 12000 bit/s; on "interpolated" Σ/max = 3400 B/3 s, the formula 2400 B/2 s.
	if b, ts, _ := Rate(cases[2].threads); BitsPerSecond(b, ts) == BitsPerSecond(3400, 3e9) {
		t.Fatal("formula equals Σ/max")
	}
}

// T-08-05 and FuzzRate seed: 1.2 GB in 7 s and 10^12 bytes do not overflow.
func TestRateLarge(t *testing.T) {
	b, ts, ok := Rate([][]Record{{{7e9, 1_200_000_000}}})
	if !ok || BitsPerSecond(b, ts) != math.Floor(1.2e9*8/7) {
		t.Fatalf("%v", BitsPerSecond(b, ts))
	}
	if k := KbitPerSecond(1_200_000_000, 7e9); k != 1_371_428 {
		t.Fatalf("kbit %d", k)
	}
	b, ts, _ = Rate([][]Record{{{1, 1e12}}})
	if BitsPerSecond(b, ts) != float64(math.MaxUint64) {
		t.Fatal("no saturation")
	}
	if _, _, ok := Rate(nil); ok {
		t.Fatal("rate of nothing")
	}
}

// T-08-25 (brief 3.4 #7, #8, #12): thread tables, the ≤ 4 chunk rule, the chunk size rule.
func TestPretestRules(t *testing.T) {
	for _, c := range []struct {
		name      string
		got, want int64
	}{
		{"down 500M 4 chunks 9 max", int64(DownThreads(500e6, 4, 9)), 1},
		{"down 500M 20 chunks 9 max", int64(DownThreads(500e6, 20, 9)), 5},
		{"down 50M", int64(DownThreads(50e6, 20, 9)), 3},
		{"down 0.5M", int64(DownThreads(0.5e6, 20, 9)), 1},
		{"down 500M 3 max", int64(DownThreads(500e6, 20, 3)), 3},
		{"up 200M", int64(UpThreads(200e6, 20, 9)), 5},
		{"up 100M", int64(UpThreads(100e6, 20, 9)), 3},
		{"up 50M", int64(UpThreads(50e6, 20, 9)), 2},
		{"up 10M", int64(UpThreads(10e6, 20, 9)), 1},
		{"up 200M 3 chunks", int64(UpThreads(200e6, 3, 9)), 1},
		{"chunk 8M", int64(ChunkSize(8e6, 4096, 4<<20)), 19456},
		{"chunk 1k", int64(ChunkSize(1e3, 4096, 4<<20)), 4096},
		{"chunk 10G", int64(ChunkSize(10e9, 4096, 1<<20)), 1 << 20},
		{"chunk NaN", int64(ChunkSize(math.NaN(), 8192, 4<<20)), 8192},
		{"median odd", Median([]int64{3, 1, 2}), 2},
		{"median even", Median([]int64{4, 1, 3, 2}), 2},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d, want %d", c.name, c.got, c.want)
		}
	}
}

func FuzzRate(f *testing.F) {
	f.Add(int64(7e9), int64(1_200_000_000), int64(1e9), int64(1e12))
	f.Add(int64(0), int64(0), int64(-5), int64(3))
	f.Fuzz(func(t *testing.T, t1, b1, t2, b2 int64) {
		b, ts, ok := Rate([][]Record{{{t1, b1}, {t2, b2}}, {{t2, b1}}})
		if ok && ts <= 0 {
			t.Fatal("t* not positive")
		}
		if v := BitsPerSecond(b, ts); v < 0 || math.IsNaN(v) {
			t.Fatal("rate")
		}
	})
}
