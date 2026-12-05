//go:build !router

package fulld

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"runtime/debug"
	"sync"

	"nmb/internal/clock"
	"nmb/internal/collector/client"
	"nmb/internal/obs/auditlog"
	"nmb/internal/obs/log"
	"nmb/internal/obs/remotewire"
	"nmb/internal/web/server"
)

// The remote log sink and the maintenance audit chain of nmbd (package AUDIT-2): the sink to
// the collector under rule R-LOG (remotewire), the chain in the state folder's audit folder
// (0700, files 0600), and maintenance mode over both. Started with the collector area.

const (
	auditFolder = "audit"
	loggingSect = "logging"
)

// remoteLive is shared by the collector area (which starts it) and the maintenance area.
type remoteLive struct {
	mu   sync.Mutex
	wire *remotewire.Wire
	mode *auditlog.Mode
}

// start builds the wiring once; a chain that cannot be opened leaves the sink without audit
// records and maintenance mode refused.
func (rl *remoteLive) start(p Places, clk clock.Clock, warn func(event, msg, reason string)) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.wire != nil {
		return
	}
	c := collectorStore{p}
	var w *remotewire.Wire
	l, err := auditlog.Open(filepath.Join(p.StateRoot, folderName, auditFolder),
		auditlog.Deps{Clock: clk, Remote: func() auditlog.Remote { return w.Remote() }})
	chain := func() string { return "" } // no chain: the sink refuses audit records
	if err == nil {
		chain = l.Chain
	} else if warn != nil {
		warn("audit_open_failed", "the maintenance audit chain cannot be opened", auditReason(err))
	}
	d := remotewire.Deps{Clock: clk, Logging: func() map[string]string { return c.rootSection(loggingSect) },
		Collector: c.Load, BoxUID: c.boxUID, Post: client.NewHTTPS(nil, revision(debug.ReadBuildInfo)), Chain: chain}
	if p.log != nil {
		d.Apply = func(s log.RemoteSink) { p.log.SetRemote(s) }
	}
	if warn != nil {
		d.Failed = func(code string) { warn("remote_sink_failed", "the remote log sink could not deliver", code) }
	}
	w = remotewire.New(d)
	if err == nil {
		rl.mode = auditlog.NewMode(l, w.Confirmer)
	}
	rl.wire = w
	go w.Run(context.Background(), rl.watch) // for the daemon's life
}

// auditReason is the class of an open failure for the log: "folder" (missing or not private:
// the unit's StateDirectory= nmbd/audit is not in place) or "io".
func auditReason(err error) string {
	if errors.Is(err, auditlog.ErrFolder) {
		return "folder"
	}
	return "io"
}

func (rl *remoteLive) watch() {
	if m := rl.modeOf(); m != nil {
		_ = m.Watch()
	}
}

func (rl *remoteLive) modeOf() *auditlog.Mode {
	if rl == nil {
		return nil
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return rl.mode
}

// state is the Remote page's sink state.
func (rl *remoteLive) state() string {
	rl.mu.Lock()
	w := rl.wire
	rl.mu.Unlock()
	if w == nil {
		return remotewire.StateOff
	}
	return w.State()
}

// maintMode is maintenance.Mode over the live mode; without one a start is refused.
type maintMode struct{ rl *remoteLive }

// targetSum is remote_target_sha256 of maintenance_on (F-04c 3.8.1).
func targetSum() string {
	s := sha256.Sum256([]byte(remotewire.TargetCollector))
	return hex.EncodeToString(s[:])
}

func (m maintMode) Start(r *server.Request) error {
	mode := m.rl.modeOf()
	if mode == nil {
		return &auditlog.Refused{Code: auditlog.CodeNoRemoteTarget}
	}
	return mode.Start(r.Ctx, "owner", auditlog.KindPerson, map[string]any{"remote_target_sha256": targetSum()})
}

func (m maintMode) Stop() error {
	if mode := m.rl.modeOf(); mode != nil {
		return mode.Stop("owner", auditlog.KindPerson, auditlog.ReasonOwner)
	}
	return nil
}

func (m maintMode) On() bool {
	mode := m.rl.modeOf()
	return mode != nil && mode.On()
}
