// Package timing picks the round trip of one echo exchange (package M-01, brief
// docs/briefs/M-01.md 3.4.4). It is pure: the engine reads the clock and the kernel's receive
// timestamp and hands the readings in.
//
// Two figures exist: the monotonic one (always valid; it includes the time until the reader
// ran) and the kernel one (the kernel's CLOCK_REALTIME receive stamp minus the wall time of the
// send; it excludes that delay, so a garbage collection or a busy single CPU does not show in
// the RTT). The kernel figure is used only when the wall clock was stable over the exchange
// (it moved with the monotonic clock within StableBound) and it is positive and not above the
// monotonic figure plus StableBound; otherwise a step of the wall clock would become a round
// trip (KF-0052, KF-0253), and the monotonic figure is used.
package timing

import "time"

// StableBound is the largest difference between the wall clock's and the monotonic clock's
// progress over one exchange that still counts as a stable wall clock (brief 3.4.4 †: an NTP
// slew of at most 500 ppm moves it by under 0.75 ms over the 1.5 s timeout).
const StableBound = time.Millisecond

// Source says which clock a round trip came from.
type Source uint8

// The sources.
const (
	Mono Source = iota
	Kernel
)

// Readings of one exchange. Wall and kernel times are ns since 1970 (UTC).
type Readings struct {
	// RTTMono is the monotonic receive reading minus the monotonic send reading.
	RTTMono time.Duration
	// WallTx and WallRx are the wall clock read right before the send and right after the read.
	WallTx, WallRx int64
	// KernelRx is the kernel's receive timestamp; KernelOK false: there was none.
	KernelRx int64
	KernelOK bool
}

// Select returns the round trip and its source.
func Select(r Readings) (time.Duration, Source) {
	if !r.KernelOK {
		return r.RTTMono, Mono
	}
	drift := time.Duration(r.WallRx-r.WallTx) - r.RTTMono
	if drift < -StableBound || drift > StableBound {
		return r.RTTMono, Mono
	}
	k := time.Duration(r.KernelRx - r.WallTx)
	if k <= 0 || k > r.RTTMono+StableBound {
		return r.RTTMono, Mono
	}
	return k, Kernel
}

// Micros is a round trip as the stored whole microseconds: the floor of ns/1000 and at least 1
// (F-04b 3.5.3; Python max(1, ns // 1000), engine.py@ad3758c:273). A round trip at or above
// the largest uint32 is capped there (it cannot happen within the timeout).
func Micros(d time.Duration) uint32 {
	us := d / time.Microsecond
	switch {
	case us < 1:
		return 1
	case us >= 1<<32-1:
		return 1<<32 - 1
	}
	return uint32(us) // #nosec G115 -- 1 <= us < 2^32 - 1, checked above
}
