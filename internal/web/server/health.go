//go:build !router

package server

import "net/http"

// GET /api/health (F-04e 4.17): the box's state as one code, no version and no names. A state
// of "failed" answers 503 with the same body (the one exception to the error body, F-04e 4.8),
// and so does a state the source gives that is none of the four: an unknown state is never
// shown as a good one.

// Health states.
const (
	HealthOK       = "ok"
	HealthDegraded = "degraded"
	HealthStarting = "starting"
	HealthFailed   = "failed"
)

func serveHealth(s *Server, x *exchange) {
	state := s.cfg.Health()
	status := http.StatusOK
	switch state {
	case HealthOK, HealthDegraded, HealthStarting:
	default:
		state, status = HealthFailed, http.StatusServiceUnavailable
	}
	writeJSON(x, status, struct {
		State string `json:"state"`
	}{state})
}
