//go:build !router

package botact

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// The helper's files in its folder.
const (
	lastName   = "last_id"
	resultName = "result.json"
	statusName = "status.json"
	pendName   = "pending" // root's, 0600: holds a chat id
)

// FileStore keeps the helper's files in its folder.
type FileStore struct{ Dir string }

// LastID is the id of the last request handled.
func (s FileStore) LastID() string {
	b, _ := readBounded(filepath.Join(s.Dir, lastName), 64)
	return strings.TrimSpace(string(b))
}

// SetLastID records it.
func (s FileStore) SetLastID(id string) error {
	return writeAtomic(filepath.Join(s.Dir, lastName), []byte(id), 0o600)
}

// Save publishes the last action's result (0644: nmbd reads it).
func (s FileStore) Save(r Result) error { return s.put(resultName, r) }

// SaveStatus publishes the bot's status (0644).
func (s FileStore) SaveStatus(st Status) error { return s.put(statusName, st) }

func (s FileStore) put(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.Dir, name), b, 0o644)
}

// Pending reads the chat waiting for the owner's confirmation.
func (s FileStore) Pending() (Pending, bool) {
	var p Pending
	return p, readJSON(filepath.Join(s.Dir, pendName), &p) == nil && p.ID > 0
}

// SetPending keeps it (0600).
func (s FileStore) SetPending(p Pending) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.Dir, pendName), b, 0o600)
}

// DropPending deletes it; a missing one is fine.
func (s FileStore) DropPending() { _ = os.Remove(filepath.Join(s.Dir, pendName)) }

// ReadResult reads the published result (nmbd's side).
func ReadResult(dir string) (Result, error) {
	var r Result
	return r, readJSON(filepath.Join(dir, resultName), &r)
}

// ReadStatus reads the published status (nmbd's side).
func ReadStatus(dir string) (Status, error) {
	var s Status
	return s, readJSON(filepath.Join(dir, statusName), &s)
}

func readJSON(p string, v any) error {
	b, err := readBounded(p, readMax)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeAtomic(p string, b []byte, mode os.FileMode) error {
	tmp := p + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode) // #nosec G304 -- the helper's own folder
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
