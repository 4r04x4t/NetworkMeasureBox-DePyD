//go:build !router

package rmbt

import (
	"math"
	"math/bits"
	"slices"
)

// Rate is the specification's rate of one direction (phase 4 and 6, brief M-08 3.4 #11,
// F-M08-03): t* is the shortest of the threads' last record times, b_k(t*) each thread's bytes
// at t*, linearly interpolated between its records around t* (from (0, 0) before its first
// record); the result is the bytes Σ b_k(t*) and t*. A thread without a record adds nothing;
// ok is false when no thread has a record or t* is 0. Integer arithmetic only, 128-bit
// products, so no direction size overflows (4.3).
func Rate(threads [][]Record) (bytes uint64, tstar int64, ok bool) {
	tstar = -1
	for _, th := range threads {
		if len(th) == 0 {
			continue
		}
		if last := th[len(th)-1].T; tstar < 0 || last < tstar {
			tstar = last
		}
	}
	if tstar <= 0 {
		return 0, 0, false
	}
	for _, th := range threads {
		bytes += at(th, tstar)
	}
	return bytes, tstar, true
}

// at is one thread's bytes at t, interpolated; records with a time below 0 or bytes going back
// are taken as they are (the reader already refused non-monotone server records).
func at(th []Record, t int64) uint64 {
	var prev Record
	for _, r := range th {
		if r.T < t {
			prev = r
			continue
		}
		if r.T == t || r.T <= prev.T || r.B <= prev.B {
			return nonNeg(r.B)
		}
		// prev.B + (r.B - prev.B) * (t - prev.T) / (r.T - prev.T), in 128 bits
		db, dt, span := uint64(r.B-prev.B), uint64(t-prev.T), uint64(r.T-prev.T) // #nosec G115 -- all > 0
		hi, lo := bits.Mul64(db, dt)
		q, _ := bits.Div64(hi, lo, span) // dt < span, so hi < span
		return nonNeg(prev.B) + q
	}
	return 0
}

func nonNeg(v int64) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}

// BitsPerSecond is bytes·8·10⁹/ns in bit/s, rounded down; saturates instead of overflowing.
func BitsPerSecond(bytes uint64, ns int64) float64 {
	return float64(scaled(bytes, 8_000_000_000, ns))
}

// KbitPerSecond is bytes·8·10⁶/ns, RTR's kbit/s (WS and CLI clients).
func KbitPerSecond(bytes uint64, ns int64) uint64 { return scaled(bytes, 8_000_000, ns) }

func scaled(bytes, mul uint64, ns int64) uint64 {
	if ns <= 0 {
		return 0
	}
	hi, lo := bits.Mul64(bytes, mul)
	d := uint64(ns)
	if hi >= d {
		return math.MaxUint64
	}
	q, _ := bits.Div64(hi, lo, d)
	return q
}

// The pretest thresholds of RTR's production client (brief M-08 3.4 #7, #12), in bit/s.
const (
	mbit = 1_000_000
)

// DownThreads is the download thread count from the pretest rate, capped at most: > 100
// Mbit/s 5, > 1 Mbit/s 3, else 1; at most 4 chunks moved in the pretest also means 1.
func DownThreads(bps float64, chunks, most int) int {
	n := 1
	switch {
	case chunks <= 4:
	case bps > 100*mbit:
		n = 5
	case bps > 1*mbit:
		n = 3
	}
	return max(1, min(n, most))
}

// UpThreads is the upload thread count: > 150 Mbit/s 5, > 80 3, > 30 2, else 1; capped.
func UpThreads(bps float64, chunks, most int) int {
	n := 1
	switch {
	case chunks <= 4:
	case bps > 150*mbit:
		n = 5
	case bps > 80*mbit:
		n = 3
	case bps > 30*mbit:
		n = 2
	}
	return max(1, min(n, most))
}

// ChunkSize is the test's chunk size: one chunk every 20 ms in total (rate / 8 / 50), rounded
// down to KiB, inside [max(4 KiB, lo), min(4 MiB, hi)] (brief M-08 3.4 #8).
func ChunkSize(bps float64, lo, hi int) int {
	lo, hi = max(lo, MinChunk), min(hi, MaxChunk)
	if math.IsNaN(bps) || bps <= 0 {
		return lo
	}
	v := bps / 8 / 50
	if v >= float64(hi) {
		return hi
	}
	s := int(v) &^ 1023
	return max(lo, min(s, hi))
}

// Median of the server ping times (RTR's figure, D7); the slice is not changed.
func Median(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]int64(nil), v...)
	slices.Sort(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return s[n/2-1] + (s[n/2]-s[n/2-1])/2
}
