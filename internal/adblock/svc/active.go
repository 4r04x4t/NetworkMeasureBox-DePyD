//go:build !router

package svc

import (
	"slices"

	"nmb/internal/adblock/lists"
)

// Package G4c: an enabled list switched off by the owner. It stays enabled: its download is
// kept and updated as before, but its names leave the policy until it is switched on again,
// which needs no new download.

// setActive switches the enabled list id on or off.
func (s *Service) setActive(id string, on *bool) Reply {
	if _, ok := lists.PresetByID(id); !ok || on == nil {
		return Reply{Code: "invalid"}
	}
	s.mu.Lock()
	i := slices.IndexFunc(s.st.Lists, func(l ListState) bool { return l.ID == id })
	if i >= 0 {
		s.st.Lists[i].Off = !*on
	}
	s.mu.Unlock()
	if i < 0 {
		return Reply{Code: "not_found"}
	}
	s.rebuild()
	s.saveDay()
	return Reply{OK: true}
}
