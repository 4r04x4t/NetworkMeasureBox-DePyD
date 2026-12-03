//go:build !router

package rtr

import "time"

// The runner's bounds of one run (brief M-04c D9; brief M-08 4.2): three control calls, the
// longest wait, both pretests, the ping, both directions with their graces, the connects and the
// quit; and what may still arrive after the byte budget stopped the run.
const (
	overshootPerStream = 256 << 10
	overshootFixed     = 1 << 20
)

// RunBound is the longest one Run may take with the largest parameters RTR may give.
func RunBound() time.Duration {
	t := time.Duration(maxDuration) * time.Second
	return 3*controlTimeout + time.Duration(maxWait)*time.Second + 2*openBound +
		2*(2*pretestD+stallBound) + pingTP + stallBound + 2*t + 3*graceW2 + quitBound
}

// Overshoot is the socket buffers of the most streams and a fixed part.
func Overshoot() uint64 { return maxThreads*overshootPerStream + overshootFixed }

// Estimate is the upper bound of one run's bytes (brief section 5) for a line of downBps and
// upBps with the test duration t: R·(t + 2d + w_2)/8·1.06 per direction. ok is false when no
// rate is known: the size is unknown (M-05 decides).
func Estimate(downBps, upBps float64, t time.Duration) (uint64, bool) {
	if downBps <= 0 || upBps <= 0 || t <= 0 {
		return 0, false
	}
	secs := (t + 2*pretestD + graceW2).Seconds()
	return uint64((downBps + upBps) * secs / 8 * 1.06), true
}
