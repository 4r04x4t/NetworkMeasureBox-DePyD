//go:build !router

package engine

import "time"

// depsExtra is the general build's part of Deps (package S-02x): RTT, when set, takes the round
// trip of each answered request as the minute books it, just before its Answered outcome; it
// must not block. The router build has no such field (rtt_router.go).
type depsExtra struct {
	RTT func(target int, txWallMs int64, rtt time.Duration)
}

// noteRTT hands one booked round trip to Deps.RTT.
func (e *Engine) noteRTT(s *pending, rtt time.Duration) {
	if e.deps.RTT != nil {
		e.deps.RTT(s.target, s.txWallNs/int64(time.Millisecond), rtt)
	}
}
