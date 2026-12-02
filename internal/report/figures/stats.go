package figures

import (
	"math"
	"slices"

	"nmb/internal/report/figures/dec"
)

// Units of the stored values per shown unit, and the shown decimals (F-05 Q3).
const (
	usPerMs        = 1000
	bpsPerMbps     = 1_000_000
	shiftMs        = 3 // decimal digits of usPerMs
	shiftMbps      = 6 // decimal digits of bpsPerMbps
	placesValue    = 2 // ms and Mbit/s
	placesShare    = 1 // shares of a speed, compliance
	placesRatioPct = 2 // loss and availability (their thresholds are fractions of a percent)
	pct            = 100
)

// Stats are the statistics of one sample (F-05 decision Q1, KF-0408).
type Stats struct {
	N                 int64
	Mean, Median, P95 Opt[dec.Fixed]
	Min, Max          Opt[dec.Fixed]
	Stddev            Opt[dec.Fixed] // sample (n-1); absent for n < 2
}

// sample is a list of non-negative values in stored units.
type sample struct {
	vals []uint64
	sum  dec.Sum
}

func (s *sample) add(v uint64) {
	s.vals = append(s.vals, v)
	s.sum.Add(v)
}

// mean returns the exact mean in shown units.
func (s *sample) mean(unit uint64, places uint8) Opt[dec.Fixed] {
	n := uint64(len(s.vals))
	if n == 0 {
		return Opt[dec.Fixed]{}
	}
	den, ok := mulOK(n, unit)
	if !ok {
		return Opt[dec.Fixed]{}
	}
	return optFixed(dec.Ratio128(s.sum.Hi, s.sum.Lo, den, 1, places))
}

// stats computes every statistic of the sample (the ping figures replace Min and Max with the
// minutes' own minimum and maximum).
func (s *sample) stats(unit uint64, shift int) Stats {
	n := len(s.vals)
	st := Stats{N: int64(n)}
	if n == 0 {
		return st
	}
	sorted := s.vals // sorted in place: the sample is owned and read only here
	slices.Sort(sorted)
	st.Mean = s.mean(unit, placesValue)
	st.Median = median(sorted, unit)
	st.P95 = value(sorted[nearestRank(n, 95)-1], unit)
	st.Min = value(sorted[0], unit)
	st.Max = value(sorted[n-1], unit)
	st.Stddev = stddev(sorted, shift)
	return st
}

// nearestRank is the 1-based nearest rank of percentile p of n values: ceil(p*n/100).
func nearestRank(n, p int) int { return (p*n + 99) / 100 }

// median is the middle value, or the mean of the two middle values for an even count.
func median(sorted []uint64, unit uint64) Opt[dec.Fixed] {
	n := len(sorted)
	if n%2 == 1 {
		return value(sorted[n/2], unit)
	}
	var s dec.Sum
	s.Add(sorted[n/2-1])
	s.Add(sorted[n/2])
	return optFixed(dec.Ratio128(s.Hi, s.Lo, 2*unit, 1, placesValue))
}

// value is one stored value in shown units.
func value(v, unit uint64) Opt[dec.Fixed] { return optFixed(dec.Ratio(v, unit, 1, placesValue)) }

// stddev is the sample standard deviation, rounded on its shortest decimal form.
func stddev(sorted []uint64, shift int) Opt[dec.Fixed] {
	n := len(sorted)
	if n < 2 {
		return Opt[dec.Fixed]{}
	}
	var mean float64
	for _, v := range sorted {
		mean += float64(v)
	}
	mean /= float64(n)
	var sq float64
	for _, v := range sorted {
		d := float64(v) - mean
		sq += d * d
	}
	return optFixed(dec.FromFloat(math.Sqrt(sq/float64(n-1)), shift, placesValue))
}

func mulOK(a, b uint64) (uint64, bool) {
	if a != 0 && b > math.MaxUint64/a {
		return 0, false
	}
	return a * b, true
}
