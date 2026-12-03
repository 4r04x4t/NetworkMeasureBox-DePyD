//go:build !router

package ookla

import (
	"crypto/subtle"
	"time"
)

// Acceptance is the owner's acceptance record (brief 4.1, B-05): the three confirmations, when,
// and the program version and archive hash it was given for. A Python `ookla_terms_accepted =
// true` has neither the personal-use confirmation nor a version, so it is never one (old Q-10):
// a migrated box asks again.
type Acceptance struct {
	PersonalUse    bool      // D-02: personal, non-commercial use of this box by its owner
	Licence        bool      // the licence and terms (--accept-license)
	Privacy        bool      // the privacy notice (--accept-gdpr)
	At             time.Time // UTC
	Version        string    // program version accepted for (D-06)
	Archive        [32]byte  // the pinned archive hash accepted for
	SummaryVersion int       // NMB's own summary text version, > 0
}

// ValidFor says whether the record allows starting the installed program: every confirmation,
// a time, a summary version and the same version and hash as the install (D-06: a new version
// asks again).
func (a Acceptance) ValidFor(in Install) bool {
	if !a.PersonalUse || !a.Licence || !a.Privacy || a.At.IsZero() || a.SummaryVersion <= 0 {
		return false
	}
	if a.Version == "" || a.Version != in.Version || a.Archive == ([32]byte{}) {
		return false
	}
	return subtle.ConstantTimeCompare(a.Archive[:], in.Archive[:]) == 1
}

// validVersion: digits and dots only, 1..16 bytes (a folder name and an argv-free value).
func validVersion(v string) bool {
	if v == "" || len(v) > 16 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c < '0' || c > '9') && c != '.' {
			return false
		}
	}
	return v[0] != '.' && v[len(v)-1] != '.'
}
