package mode

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// PendingFormat is the record's format id (brief 7.2).
const PendingFormat = "nmb-netd-pending/1"

const maxPending = 4096

// Pending is a person's change not yet confirmed.
type Pending struct {
	Format   string `json:"format"`
	ChangeID string `json:"change_id"`
	Kind     string `json:"kind"`
	Previous string `json:"previous"`
	Target   string `json:"target"`
	Created  int64  `json:"created_ts"`
	Boot     string `json:"boot"`
}

// ValidChangeID accepts 1-64 characters of [A-Za-z0-9_-].
func ValidChangeID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		ok := c == '-' || c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !ok {
			return false
		}
	}
	return true
}

// FileStore keeps the record in one file of netd's own state folder.
type FileStore struct{ Path string }

// Load reads the record as untrusted input: a link, a non-regular file, an oversize or a
// record that does not parse strictly is an error, which Start treats as not confirmed.
func (f FileStore) Load() (*Pending, error) {
	fd, err := os.OpenFile(f.Path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer fd.Close()
	if fi, err := fd.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, errors.New("pending record is not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(fd, maxPending+1))
	if err != nil || len(b) > maxPending {
		return nil, errors.New("pending record too large or unreadable")
	}
	return parsePending(b)
}

func parsePending(b []byte) (*Pending, error) {
	var p Pending
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return nil, err
	}
	if p.Format != PendingFormat || !ValidChangeID(p.ChangeID) || !Valid(p.Previous) || !Valid(p.Target) {
		return nil, errors.New("pending record invalid")
	}
	return &p, nil
}

// Save writes the record atomically (temp file, fsync, rename).
func (f FileStore) Save(p Pending) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".pending-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, werr := tmp.Write(b)
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return werr
	}
	return os.Rename(tmp.Name(), f.Path)
}

// Clear removes the record.
func (f FileStore) Clear() error {
	err := os.Remove(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
