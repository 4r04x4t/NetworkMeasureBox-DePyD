package config

import (
	"crypto/rand"
	"crypto/sha256"
	"time"

	"nmb/internal/config/bridgemode"
	"nmb/internal/config/ini"
	"nmb/internal/pwhash"
)

// The store mode of the migration (brief 3.8, O-F04-249) and the derived admin hash of a
// Python-written file (brief 3.10; O-F04-183).

// BridgeCheckPeriod is the period of the hourly check (python_commit, native_version).
const BridgeCheckPeriod = time.Hour

const (
	keyAdminHash  = "web.admin_password_hash"
	kindConflict  = "bridge_conflict"
	adminSection  = "web"
	adminPlainKey = "admin_password"
)

// decideMode asks the wiring's facts; no facts reader means a native box.
func (s *Store) decideMode() bridgemode.Mode {
	if s.opts.Bridge == nil {
		return bridgemode.Mode{Writes: true}
	}
	return bridgemode.Decide(s.opts.Bridge())
}

// Mode is the store's current mode.
func (s *Store) Mode() bridgemode.Mode { return *s.mode.Load() }

// setMode stores m and reports a conflict once.
func (s *Store) setMode(m bridgemode.Mode) {
	s.mode.Store(&m)
	if m.Conflict != "" {
		s.emit(kindConflict, "", []string{m.Conflict})
	}
}

// startBridgeCheck runs the hourly check: a store that writes and finds a failing check reads
// only from then on, keeping its published snapshot; it never goes back to writing in a run.
func (s *Store) startBridgeCheck() {
	if s.opts.Bridge == nil {
		return
	}
	tk := s.opts.Clock.NewTicker(BridgeCheckPeriod)
	done := make(chan struct{})
	s.stopBridge = func() { tk.Stop(); close(done) }
	go func() {
		for {
			select {
			case <-tk.C():
				s.CheckBridge()
			case <-done:
				return
			}
		}
	}()
}

// CheckBridge decides the mode again (the hourly check).
func (s *Store) CheckBridge() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.Mode().Writes {
		return
	}
	if m := s.decideMode(); !m.Writes {
		s.setMode(m)
	}
}

// modeRefusal refuses a write while the store reads only (O-F04-249).
func (s *Store) modeRefusal() error {
	m := s.Mode()
	if m.Writes {
		return nil
	}
	is := Issue{Code: m.Code, Severity: severity(s.opts.Table, m.Code)}
	if m.StateID != "" {
		is.Details = map[string]any{"state_id": m.StateID}
	}
	return &ValidationError{Issues: []Issue{is}}
}

// derivedAdminHash gives a Python-written file without a hash the hash of its plain admin
// password, in memory only and re-derived when the plain line changes (O-F04-183). The plain
// value never leaves this function.
func (s *Store) derivedAdminHash(doc *ini.Doc, values Values) {
	if s.Mode().Code != bridgemode.CodePythonWrites || values[keyAdminHash] != "" {
		return
	}
	o, ok := doc.Get(adminSection, adminPlainKey)
	if !ok || o.Value == "" {
		return
	}
	sum := sha256.Sum256([]byte(o.Value))
	if s.derived.phc == "" || s.derived.sum != sum {
		phc, err := pwhash.Hash(o.Value, rand.Reader)
		if err != nil {
			return
		}
		s.derived.sum, s.derived.phc = sum, phc
	}
	values[keyAdminHash] = s.derived.phc
}
