//go:build !router

package main

import (
	"context"
	"time"

	"nmb/internal/clock"
	"nmb/internal/collector/logstore"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
	obslog "nmb/internal/obs/log"
)

// The serve's upkeep (brief S-13 5.4, 6.4): once an hour the delayed delete after a withdrawn
// consent and the quiet-box warning; once a day retention when --keep-days is set.
const (
	maintEvery   = time.Hour
	pruneEvery   = 24 * time.Hour
	evPruned     = "collector_pruned"
	evLogsPruned = "collector_logs_pruned"
	evAuditPrune = "collector_audit_pruned"
	evWithdrawn  = "collector_withdrawn_deleted"
	evQuiet      = "collector_box_quiet"
	evMaintError = "collector_upkeep_failed"
	dayMs        = int64(24 * time.Hour / time.Millisecond)
)

type upkeep struct {
	st        *store.Store
	clk       clock.Clock
	log       *obslog.Logger
	keepDays  int64
	quietFor  time.Duration
	lastPrune clock.Mono
	// logs and logKeepDays: the box log lines, pruned once a day (nil or 0: not pruned here).
	logs        *logstore.Store
	logKeepDays int
	lastLogs    clock.Mono
	// auditKeepDays: the audit records' retention (0: kept); lastAudit its last pass.
	auditKeepDays int64
	lastAudit     clock.Mono
	warned        map[string]bool // quiet boxes already named, until they upload again
}

func newUpkeep(st *store.Store, clk clock.Clock, log *obslog.Logger, keepDays int64, quietHours int64) *upkeep {
	return &upkeep{st: st, clk: clk, log: log, keepDays: keepDays, quietFor: time.Duration(quietHours) * time.Hour,
		warned: map[string]bool{}}
}

// run does one pass at once, then one an hour until ctx ends.
func (u *upkeep) run(ctx context.Context) {
	t := u.clk.NewTicker(maintEvery)
	defer t.Stop()
	for {
		u.pass()
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
	}
}

func (u *upkeep) pass() {
	now := u.clk.Wall().UnixMilli()
	if p, err := u.st.DeleteWithdrawn(now); err != nil {
		u.log.Error(evMaintError, "delayed delete failed", err)
	} else if p.Reports+p.Events > 0 {
		u.log.Info(evWithdrawn, "reports and events deleted 24 h after the consent was withdrawn",
			obslog.Int("reports", p.Reports), obslog.Int("events", p.Events))
	}
	u.prune(now)
	u.pruneLogs()
	u.pruneAudit(now)
	u.quiet(now)
}

func (u *upkeep) prune(now int64) {
	mono := u.clk.Mono()
	if u.keepDays <= 0 || (!u.lastPrune.IsZero() && mono.Sub(u.lastPrune) < pruneEvery) {
		return
	}
	u.lastPrune = mono
	p, err := u.st.Prune(now - u.keepDays*dayMs)
	if err != nil {
		u.log.Error(evMaintError, "retention failed", err)
		return
	}
	u.log.Info(evPruned, "measurements older than the kept days deleted", obslog.Int("speedtests", p.Speedtests),
		obslog.Int("ping_hours", p.PingHours), obslog.Int("events", p.Events), obslog.Int("commands", p.Commands),
		obslog.Int("conflicts", p.Conflicts))
}

// pruneLogs deletes the box log day files older than logKeepDays, once a day.
func (u *upkeep) pruneLogs() {
	mono := u.clk.Mono()
	if u.logs == nil || u.logKeepDays <= 0 || (!u.lastLogs.IsZero() && mono.Sub(u.lastLogs) < pruneEvery) {
		return
	}
	u.lastLogs = mono
	n, err := u.logs.Prune(u.clk.Wall(), u.logKeepDays)
	if err != nil {
		u.log.Error(evMaintError, "log retention failed", err)
		return
	}
	u.log.Info(evLogsPruned, "box log day files older than the kept days deleted", obslog.Int("files", int64(n)))
}

// pruneAudit deletes audit records older than auditKeepDays, once a day.
func (u *upkeep) pruneAudit(now int64) {
	mono := u.clk.Mono()
	if u.auditKeepDays <= 0 || (!u.lastAudit.IsZero() && mono.Sub(u.lastAudit) < pruneEvery) {
		return
	}
	u.lastAudit = mono
	p, err := u.st.PruneAudit(now - u.auditKeepDays*dayMs)
	if err != nil {
		u.log.Error(evMaintError, "audit retention failed", err)
		return
	}
	u.log.Info(evAuditPrune, "audit records older than the kept days deleted", obslog.Int("records", p.Records),
		obslog.Int("conflicts", p.Conflicts), obslog.Int("streams", p.Streams))
}

// quiet names each box that has not uploaded for quietFor, once until it uploads again.
func (u *upkeep) quiet(now int64) {
	if u.quietFor <= 0 {
		return
	}
	uids, err := u.st.QuietBoxes(now - u.quietFor.Milliseconds())
	if err != nil {
		u.log.Error(evMaintError, "quiet-box check failed", err)
		return
	}
	still := make(map[string]bool, len(uids))
	for _, uid := range uids {
		still[uid] = true
		if !u.warned[uid] {
			u.log.Warn(evQuiet, "a box has not uploaded for a while", obslog.Str("box", shownID(uid)),
				obslog.Int("hours", int64(u.quietFor/time.Hour)))
		}
	}
	u.warned = still
}

// shownID is a stored id for a log line: one that breaks the id rule (a Python-made row may hold
// any text) is never written out.
func shownID(uid string) string {
	if wire.BoxUIDValid([]byte(uid)) {
		return uid
	}
	return "(an id outside the rule; see check)"
}
