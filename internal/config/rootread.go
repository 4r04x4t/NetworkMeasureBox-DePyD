package config

import (
	"context"
	"unicode/utf8"

	"nmb/internal/config/bridgemode"
	"nmb/internal/config/ini"
	"nmb/internal/statefile"
)

// Reading a Python-written nmb.conf through the root component (brief 3.8 row "Python side
// writes"; F-04d 4.10.4 bridge-config-read): the store never opens CONFIG/nmb.conf in that
// state; it asks for the bytes and their identity, polls with if_changed_from, and validates
// the bytes as outside input. And the "fewer keys" rule of the watcher (brief 3.2, T-32).

// BridgeText is bridge-config-read's answer.
type BridgeText struct {
	Text      []byte
	Identity  string // the file identity the root saw (dev, ino, size, mtime)
	Unchanged bool   // if_changed_from matched: no text
}

// reasonOutsideInput marks bytes that are not a settings text (not UTF-8, over the limit).
const reasonOutsideInput statefile.Reason = "outside_input"

// viaRoot reports whether the file is read through the root component.
func (s *Store) viaRoot() bool {
	return s.opts.BridgeRead != nil && s.Mode().Code == bridgemode.CodePythonWrites
}

// readViaRoot asks bridge-config-read; ok is false when nothing changed since from.
func (s *Store) readViaRoot(from string) (reading, string, bool) {
	ans, err := s.opts.BridgeRead(context.Background(), from)
	switch {
	case err != nil:
		return reading{state: StateUnreadable, reason: statefile.ReasonIO}, from, true
	case ans.Unchanged:
		return reading{}, from, false
	case len(ans.Text) > MaxFileBytes || !utf8.Valid(ans.Text):
		return reading{state: StateUnreadable, reason: reasonOutsideInput}, ans.Identity, true
	}
	return reading{text: ans.Text, state: StateOK}, ans.Identity, true
}

// pollRoot is the watcher's poll in the Python-writes state. The caller holds s.mu.
func (s *Store) pollRoot() {
	r, id, changed := s.readViaRoot(s.rootID)
	if !changed || !s.acceptFewer(r, id) {
		return
	}
	s.rootID = id
	s.publishOutside(r)
}

// fileKeys counts the key lines of a text.
func fileKeys(text []byte) int {
	n := 0
	for _, e := range ini.Parse(text).Entries() {
		if e.Kind == ini.KindOption {
			n++
		}
	}
	return n
}

// acceptFewer is the "fewer keys" rule: a readable text with fewer key lines than the published
// one is published only when the same identity is seen again at the next poll (a file cut
// while being written is retried, a real removal stands after one poll).
func (s *Store) acceptFewer(r reading, id string) bool {
	if r.state != StateOK || fileKeys(r.text) >= s.Snapshot().fileKeys {
		s.fewer = ""
		return true
	}
	if s.fewer == id {
		s.fewer = ""
		return true
	}
	s.fewer = id
	return false
}
