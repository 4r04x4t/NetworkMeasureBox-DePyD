//go:build !router

package ooklasvc

import (
	"context"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed/ookla"
)

// The server list (package AUTO follow-up): a list run is no test, but it does reach Ookla, so
// the service keeps a good list for listFresh and starts the program for a list at most once in
// listGap, never while a test runs (busy). A refusal is rate_limited or busy; a stale good list
// is answered rather than nothing.
const (
	listFresh = time.Hour
	listGap   = time.Minute
)

type listCache struct {
	mu    sync.Mutex
	good  *ookla.Output
	at    clock.Mono // when good was made
	tried clock.Mono // the newest start of a list run
}

func (s *Server) serverList(ctx context.Context) Response {
	if s.Servers == nil {
		return Response{Refused: "bad_request"}
	}
	c := &s.list
	c.mu.Lock()
	defer c.mu.Unlock()
	now := s.Clock.Mono()
	if c.good != nil && now.Sub(c.at) < listFresh {
		return Response{Output: c.good}
	}
	if !c.tried.IsZero() && now.Sub(c.tried) < listGap {
		if c.good != nil {
			return Response{Output: c.good}
		}
		return Response{Refused: "rate_limited"}
	}
	if !s.busy.TryLock() {
		return Response{Refused: "busy"}
	}
	defer s.busy.Unlock()
	c.tried = now
	out := s.Servers(ctx)
	if out.Exit == 0 && !out.Overflow && !out.TimedOut && !out.Cancelled {
		if _, err := ookla.ParseServers(out.Stdout); err == nil {
			o := ookla.Output{Exit: 0, Stdout: out.Stdout}
			c.good, c.at = &o, s.Clock.Mono()
			return Response{Output: c.good}
		}
	}
	s.log("ookla_svc_list_failed")
	return Response{Output: &out}
}
