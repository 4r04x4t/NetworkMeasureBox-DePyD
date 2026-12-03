//go:build !router

package cloudflare

import "math/bits"

// Rate is floor(bytes × 8 × 10^9 / windowNs) in bit/s, exact for every byte count with a
// 128-bit intermediate (brief 4.2 step 5; the plain 64-bit product overflows near 1.5 Gbit/s
// over 6 s). windowNs 0 gives 0; callers never pass it (window_short first).
func Rate(bytes, windowNs uint64) uint64 {
	if windowNs == 0 {
		return 0
	}
	hi, lo := bits.Mul64(bytes, 8_000_000_000)
	if hi >= windowNs {
		return ^uint64(0) // beyond 64 bits: no real line; Div64 would panic
	}
	q, _ := bits.Div64(hi, lo, windowNs)
	return q
}

// impossible says rate > 1.05 × link, exactly (128-bit products).
func impossible(rate, link uint64) bool {
	h1, l1 := bits.Mul64(rate, 1000)
	h2, l2 := bits.Mul64(link, impossiblePerMil)
	return h1 > h2 || h1 == h2 && l1 > l2
}
