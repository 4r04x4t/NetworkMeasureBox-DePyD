//go:build router

package runner

import (
	"context"

	"nmb/internal/clock"
)

// withCross is the general build's cross-traffic figure (package G7a); the router build keeps
// its runner as it is (no gateway counters either: package GAPS-4).
func (r *Runner) withCross(raw []byte, _ usageRun, _ clock.Mono, _ wanRead) []byte { return raw }

type wanRead struct{}

func (r *Runner) wanStart(context.Context) wanRead { return wanRead{} }

func (r *Runner) wanEnd(context.Context, wanRead) wanRead { return wanRead{} }
