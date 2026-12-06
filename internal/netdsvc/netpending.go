//go:build !router

package netdsvc

import (
	"context"
	"strings"
	"time"

	"nmb/internal/clock"
	"nmb/netd/mode"
)

// The end of a timed settings change: confirmed, reverted on request, or undone when its time
// runs out. The guided self test's timed changes (GAPS6 item 4; Python's 45-minute restore service).
const (
	// OpNetRevert undoes a pending change at once (the self test's restore step).
	OpNetRevert = "net.revert"
	// ScenarioPrefix marks the self test's changes: only they may ask for a confirm time up to
	// ScenarioDeadline.
	ScenarioPrefix   = "selftest-"
	ScenarioDeadline = 45 * time.Minute
)

// netDeadline is a request's confirm time; false: the request may not ask for it.
func netDeadline(r NetRequest) (time.Duration, bool) {
	if r.DeadlineS == 0 {
		return mode.DefaultDeadline, true
	}
	d := time.Duration(r.DeadlineS) * time.Second
	return d, strings.HasPrefix(r.ChangeID, ScenarioPrefix) && d >= mode.MinDeadline && d <= ScenarioDeadline
}

// netRevert undoes the pending change r names at once.
func (m *ModeCtl) netRevert(ctx context.Context, r NetRequest) NetReply {
	n := m.net
	if n.pending == nil || n.pending.ChangeID != r.ChangeID {
		return NetReply{Code: mode.CodeUnknownChange}
	}
	n.logf("netd net: change %s reverted on request", r.ChangeID)
	m.netRestore(ctx)
	return NetReply{Applied: true}
}

func (m *ModeCtl) netConfirm(r NetRequest) NetReply {
	n := m.net
	if n.pending == nil || n.pending.ChangeID != r.ChangeID {
		return NetReply{Code: mode.CodeUnknownChange}
	}
	n.pending = nil
	_ = n.store.savePending(nil)
	return NetReply{Applied: true}
}

// netTick reverts a change whose confirm time ran out.
func (m *ModeCtl) netTick(ctx context.Context, now clock.Mono) {
	n := m.net
	if n == nil || n.pending == nil || now.Before(n.deadline) {
		return
	}
	n.logf("netd net: change %s not confirmed in time: reverting", n.pending.ChangeID)
	m.netRestore(ctx)
}

// netRestore puts the values and the mode from before the pending change back.
func (m *ModeCtl) netRestore(ctx context.Context) {
	n := m.net
	prev := n.pending.Previous
	n.undoMode = n.pending.Mode
	n.pending = nil
	m.netUndo(ctx, prev, "")
}
