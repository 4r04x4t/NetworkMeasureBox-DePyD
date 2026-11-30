package config

import (
	"crypto/rand"

	"nmb/internal/config/bridgemode"
	"nmb/internal/identity"
)

// The box id step at Open (brief 3.5, 5.3): it runs in every mode and writes only in the mode
// writes (C01-R07); a new id only with a native collector (K2).

const componentCollector = "collector"

// resolveBoxID runs identity.Resolve with the store's facts and reports its events.
func (s *Store) resolveBoxID() {
	if s.opts.Identity == nil {
		return
	}
	r := identity.Resolve(s.opts.Identity, identity.Facts{Writes: s.Mode().Writes, CollectorNative: s.collectorNative()}, rand.Reader)
	s.boxID = r
	for _, e := range r.Events {
		var keys []string
		if e.Reason != "" {
			keys = []string{e.Reason}
		}
		s.emit(e.Kind, "", keys)
	}
}

// collectorNative: a native box, or a bridge state whose collector component is native.
func (s *Store) collectorNative() bool {
	if s.opts.Bridge == nil {
		return true
	}
	f := s.opts.Bridge()
	if f.State == nil {
		return bridgemode.Decide(f).Writes // no state file: native only on a native box
	}
	return f.State.Components[componentCollector] == "native"
}

// BoxID is the box id in effect ("" = none) and the box_uid status.
func (s *Store) BoxID() (string, string) { return s.boxID.ID, s.boxID.Status }
