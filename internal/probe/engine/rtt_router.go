//go:build router

package engine

import "time"

// depsExtra is empty on the router: it keeps no history database (rtt_general.go).
type depsExtra struct{}

// noteRTT does nothing on the router.
func (*Engine) noteRTT(*pending, time.Duration) {}
