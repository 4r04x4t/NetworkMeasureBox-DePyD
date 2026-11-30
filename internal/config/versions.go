package config

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"nmb/internal/statefile"
)

// Kept versions (F-04a 3.10.5; F-04c 3.9.3 row STATE/config/backups/): the file before each
// save, named nmb.conf.<seq>.<UTC yyyymmddThhmmssZ>.<reason>, mode 0600 (they hold secrets);
// <seq> grows strictly, so two saves in one second or after the clock was set back still give
// distinct names (O-F04-015).

const (
	versionPrefix = FileName + "."
	versionTime   = "20060102T150405Z"
)

// version is one kept file.
type version struct {
	name string
	seq  uint64
}

// listVersions returns the kept versions, oldest first.
func (s *Store) listVersions() ([]version, error) {
	names, err := s.verDir.names()
	if err != nil {
		return nil, err
	}
	var out []version
	for _, n := range names {
		rest, ok := strings.CutPrefix(n, versionPrefix)
		if !ok {
			continue
		}
		seqText, _, _ := strings.Cut(rest, ".")
		seq, err := strconv.ParseUint(seqText, 10, 64)
		if err != nil {
			continue
		}
		out = append(out, version{name: n, seq: seq})
	}
	slices.SortFunc(out, func(a, b version) int { return cmp.Compare(a.seq, b.seq) })
	return out, nil
}

// Versions returns the names of the kept versions, oldest first.
func (s *Store) Versions() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vs, err := s.listVersions()
	names := make([]string, 0, len(vs))
	for _, v := range vs {
		names = append(names, v.name)
	}
	return names, err
}

// versionRule is the rule of a kept version.
func (s *Store) versionRule() statefile.FileRule {
	return statefile.FileRule{UID: s.opts.UID, GID: statefile.AnyGroup, Mode: versionMode, MaxBytes: MaxFileBytes}
}

// keepVersion writes text as the next version and removes the oldest beyond the limit.
func (s *Store) keepVersion(text []byte, reason string) (string, error) {
	vs, err := s.listVersions()
	if err != nil {
		return "", err
	}
	next := uint64(1)
	if len(vs) > 0 {
		next = vs[len(vs)-1].seq + 1
	}
	name := versionPrefix + fmt.Sprintf("%06d", next) + "." +
		s.opts.Clock.Wall().UTC().Format(versionTime) + "." + reason
	if err := s.versions.WriteAtomic(name, text, s.versionRule()); err != nil {
		return "", err
	}
	for i := 0; i < len(vs)+1-s.opts.MaxVersions; i++ {
		_ = s.versions.Remove(vs[i].name) // an old version left over only takes space
	}
	return name, nil
}
