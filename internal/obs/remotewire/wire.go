//go:build !router

// Package remotewire is nmbd's wiring of the remote log sink to the collector (package AUDIT-2,
// the P-10 part; brief S-13 7.1; rule R-LOG, F-04a 3.9.3): the sink is built while [logging]
// remote_target is "collector" and the collector is enabled, ready and shares diagnostics; its
// level is remote_level; it posts with client.LogsPoster over the uploads' transport (the same
// token, certificate check and pin). It is built again when any of these change, and handed to
// the daemon's log core and to the maintenance audit chain.
package remotewire

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/collector/client"
	"nmb/internal/collector/wire"
	"nmb/internal/obs/auditlog"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/remote"
)

// The values of the Remote page's sink state (the sink's own states pass through).
const (
	StateOK  = "ok"
	StateOff = remote.StateOff
	// TargetCollector is the remote_target value of the collector.
	TargetCollector = "collector"
	// Every is how often the settings are read again and the mode's rule checked.
	Every = 30 * time.Second
)

// Deps are the wiring's outside parts.
type Deps struct {
	Clock     clock.Clock
	Logging   func() map[string]string // root's [logging] section
	Collector func() (client.Settings, error)
	BoxUID    func() string
	Post      client.Poster
	Chain     func() string // the audit chain's id (auditlog.Log.Chain)
	// Apply hands the sink to the log core (nil: none).
	Apply  func(obslog.RemoteSink)
	Failed func(code string)
}

// Wire holds the sink in effect.
type Wire struct {
	d    Deps
	mu   sync.Mutex
	sink *remote.Sink
	key  string
}

// New makes the wiring; Refresh builds the first sink.
func New(d Deps) *Wire { return &Wire{d: d} }

// settings is what the sink is built from.
type settings struct {
	set client.Settings
	lvl obslog.Level
	uid string
}

// read gives the settings and their key ("" when R-LOG does not hold).
func (w *Wire) read() (settings, string) {
	lg := w.d.Logging()
	if !strings.EqualFold(strings.TrimSpace(lg["remote_target"]), TargetCollector) {
		return settings{}, ""
	}
	set, err := w.d.Collector()
	uid := w.d.BoxUID()
	if err != nil || !set.LogsReady() || !wire.BoxUIDValid([]byte(uid)) {
		return settings{}, ""
	}
	lvl := obslog.LevelInfo
	if v := strings.TrimSpace(lg["remote_level"]); v != "" {
		lvl, _ = obslog.ParseConfigLevel(v)
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{lvl.String(), set.URL, set.Token, set.Fingerprint, uid}, "\x00")))
	return settings{set: set, lvl: lvl, uid: uid}, hex.EncodeToString(sum[:])
}

// Refresh builds the sink again when the settings changed (or drops it when R-LOG stopped
// holding) and hands it on.
func (w *Wire) Refresh() {
	s, key := w.read()
	w.mu.Lock()
	if key == w.key && (key == "") == (w.sink == nil) {
		w.mu.Unlock()
		return
	}
	old := w.sink
	w.sink, w.key = nil, key
	if key != "" {
		w.sink = remote.New(remote.Options{Clock: w.d.Clock, Target: remote.Target{Kind: remote.KindCollector}, Level: s.lvl,
			Collector: &remote.CollectorLink{Post: client.LogsPoster(w.d.Post, s.set), BoxUID: s.uid, Chain: w.d.Chain},
			Failed:    w.d.Failed})
	}
	sink := w.sink
	w.mu.Unlock()
	if w.d.Apply != nil {
		if sink != nil {
			w.d.Apply(sink)
		} else {
			w.d.Apply(nil)
		}
	}
	if old != nil {
		old.Close()
	}
}

// current is the sink in effect (nil: none).
func (w *Wire) current() *remote.Sink {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sink
}

// Remote is the sink for the audit chain (auditlog.Deps.Remote); nil without one.
func (w *Wire) Remote() auditlog.Remote {
	if s := w.current(); s != nil {
		return s
	}
	return nil
}

// Confirmer is the sink for maintenance mode; nil without one.
func (w *Wire) Confirmer() auditlog.Confirmer {
	if s := w.current(); s != nil {
		return s
	}
	return nil
}

// State is the Remote page's sink state: off, ok, collector_no_logs, remote_lost, or the
// sink's own state while it is not up (connecting, target_invalid, ...).
func (w *Wire) State() string {
	s := w.current()
	if s == nil {
		return StateOff
	}
	if st := s.State(); st != remote.StateUp {
		return st
	}
	return StateOK
}

// Run reads the settings again every Every and runs tick (the mode's watch) until ctx ends.
func (w *Wire) Run(ctx context.Context, tick func()) {
	t := w.d.Clock.NewTicker(Every)
	defer t.Stop()
	for {
		w.Refresh()
		if tick != nil {
			tick()
		}
		select {
		case <-ctx.Done():
			w.Close()
			return
		case <-t.C():
		}
	}
}

// Close stops the sink.
func (w *Wire) Close() {
	w.mu.Lock()
	s := w.sink
	w.sink, w.key = nil, ""
	w.mu.Unlock()
	if s != nil {
		s.Close()
	}
}
