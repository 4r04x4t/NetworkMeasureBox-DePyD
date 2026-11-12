package clock

import (
	"math"
	"time"
)

// Mono is an opaque in-process instant (F-04d 4.9.5, the Mono row; 4.16: type Mono struct{
// unexported }). It is measured from the origin of the source that made it. No method returns
// its nanoseconds; the zero value stays zero under Add; Sub with a zero operand is 0; Sub, Before
// and After of two Monos of different sources are a programming error that gives 0 and false.
// So a Mono cannot be built from a number, stored, sent or turned into mono_ms (T-CLK-1).
type Mono struct {
	src *origin // nil for the zero value
	ns  int64   // nanoseconds after the source's origin
}

// origin identifies a source by its address. It has a field so that two origins never share
// an address (pointers to zero-size values may be equal).
type origin struct{ _ byte }

func (m Mono) sameSource(u Mono) bool { return m.src != nil && m.src == u.src }

// Sub is m minus u, or 0 when either is zero or they come from different sources.
func (m Mono) Sub(u Mono) time.Duration {
	if !m.sameSource(u) {
		return 0
	}
	return time.Duration(satAdd(m.ns, -max(u.ns, -math.MaxInt64)))
}

// Add is m moved by d; the zero Mono stays zero.
func (m Mono) Add(d time.Duration) Mono {
	if m.src == nil {
		return Mono{}
	}
	return Mono{src: m.src, ns: satAdd(m.ns, int64(d))}
}

// Before reports whether m is before u; false for a zero Mono or another source's.
func (m Mono) Before(u Mono) bool { return m.sameSource(u) && m.ns < u.ns }

// After reports whether m is after u; false for a zero Mono or another source's.
func (m Mono) After(u Mono) bool { return m.sameSource(u) && m.ns > u.ns }

// IsZero reports whether m is the zero Mono.
func (m Mono) IsZero() bool { return m.src == nil }

// satAdd adds without wrapping around: a result beyond the int64 range is clamped.
func satAdd(a, b int64) int64 {
	switch {
	case b > 0 && a > math.MaxInt64-b:
		return math.MaxInt64
	case b < 0 && a < math.MinInt64-b:
		return math.MinInt64
	}
	return a + b
}

// ManualSource makes Monos for fakes (F-04d 4.9.5, "Manual source for fakes"; 4.16): each source
// has its own origin, never boottime's and never zero. Only the test bed and C-05's own tests
// may use it (hermeticcheck rule manualsource).
type ManualSource struct {
	o *origin
}

// NewManualSource returns a source with a fresh origin (F-04d 4.9.5; 4.16).
func NewManualSource() *ManualSource { return &ManualSource{o: &origin{}} }

// Mono returns the Mono that lies elapsed after the source's origin. A negative elapsed is
// refused with a panic (F-04d 4.9.5: "elapsed < 0 is refused (panic in tests)").
func (s *ManualSource) Mono(elapsed time.Duration) Mono {
	if elapsed < 0 {
		panic("clock: ManualSource.Mono with a negative elapsed time")
	}
	return Mono{src: s.o, ns: int64(elapsed)}
}
