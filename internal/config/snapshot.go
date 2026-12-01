package config

import (
	"slices"

	"nmb/internal/config/schema"
)

// Snapshot is one published, immutable state of the settings (brief 5.2). A value of class
// secret leaves only through Secret (C01-R04).
type Snapshot struct {
	id                  SnapshotID
	state               State
	reason              string
	values              Values
	issues              []Issue
	userAgentIgnored    string
	table               *schema.Table
	fileKeys            int // key lines of the file it came from (the watcher's "fewer keys" rule)
	contractUnconfirmed bool
}

// ContractUnconfirmed is true while the [isp] values are the example's placeholders and the
// owner has not answered (brief 3.11, decision Q2): results judged meanwhile are marked.
func (s *Snapshot) ContractUnconfirmed() bool { return s.contractUnconfirmed }

// ID is the snapshot id.
func (s *Snapshot) ID() SnapshotID { return s.id }

// State is the file's state at the load and the reason of an unreadable file.
func (s *Snapshot) State() (State, string) { return s.state, s.reason }

// Issues are the load's findings (no values).
func (s *Snapshot) Issues() []Issue { return slices.Clone(s.issues) }

// UserAgentModeIgnored is the status field user_agent_mode_ignored ("" = none; F-04a 3.14).
func (s *Snapshot) UserAgentModeIgnored() string { return s.userAgentIgnored }

// Get returns the canonical text of a key that is not secret; ok is false for a key without a
// value, an unknown key and a secret key (use Secret).
func (s *Snapshot) Get(name string) (string, bool) {
	k, known := s.table.Lookup(name)
	if !known || k.Class == schema.ClassSecret {
		return "", false
	}
	v, ok := s.values[name]
	return v, ok
}

// Secret returns a secret key's value wrapped so that it never prints.
func (s *Snapshot) Secret(name string) schema.Secret {
	k, known := s.table.Lookup(name)
	if !known || k.Class != schema.ClassSecret {
		return schema.NewSecret("")
	}
	return schema.NewSecret(s.values[name])
}
