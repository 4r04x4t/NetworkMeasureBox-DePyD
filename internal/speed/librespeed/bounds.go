package librespeed

import "time"

// EngineVersion is the engine's record version (a row's engine_version; brief M-04c R7).
const EngineVersion = "m17.1"

// The runner's bounds of one run (brief M-04c D9): the list fetch, the choice, each direction's
// window with its slack, and the cleanup; and what may still arrive after the budget stop.
const (
	// ChoiceBound bounds the choice of a server (probes and the check of the chosen one).
	ChoiceBound = 10 * time.Second
	// DirectionSlack is a direction's time beyond its window (connects, ramp, drain).
	DirectionSlack = 15 * time.Second
	// CleanupBound is the time after the last direction.
	CleanupBound = 10 * time.Second
	// overshootPerStream and overshootFixed: socket buffers in flight per stream and in all.
	overshootPerStream = 256 << 10
	overshootFixed     = 1 << 20
)

// RunBound is the longest one Run with cfg may take: list fetch + choice + 2 x (window +
// slack) + cleanup. A window outside the engine's range counts as the longest one.
func RunBound(cfg Config) time.Duration {
	w := cfg.Window
	if w < minWindow || w > maxWindow {
		w = maxWindow
	}
	return listTimeout + ChoiceBound + 2*(w+DirectionSlack) + CleanupBound
}

// Overshoot is what may still arrive after the engine stopped at its byte budget: the
// download streams' socket buffers and a fixed part. A stream count outside 1..8 counts as 8.
func Overshoot(cfg Config) uint64 {
	n := cfg.Streams
	if n < 1 || n > maxStreams {
		n = maxStreams
	}
	return uint64(n)*overshootPerStream + overshootFixed // #nosec G115 -- 1..8
}
