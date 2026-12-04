//go:build !router

package settings

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"nmb/internal/clock"
)

// Reload bounds (brief S-13 6.2, S13-R5).
const (
	CheckEvery = 250 * time.Millisecond // the file's identity is looked at no more often
	StaleFor   = 60 * time.Second       // a broken file: the last good snapshot serves this long
)

// fileID is what tells a changed file: device, inode, size and modification time.
type fileID struct {
	dev, ino uint64
	size     int64
	mtime    int64
	missing  bool
}

// Holder keeps the running server's snapshot and reloads it when the file changes, so a CLI's
// token-revoke takes effect within CheckEvery without a signal. A file that does not parse
// must not fail open: the old snapshot serves for StaleFor, then Current refuses.
type Holder struct {
	path string
	clk  clock.Clock

	mu       sync.Mutex
	snap     *Snapshot
	id       fileID
	checked  clock.Mono
	brokenAt clock.Mono // zero while the file is good
	onChange func(broken bool)
}

// NewHolder loads the file once; a file that does not parse at start refuses the start.
func NewHolder(dir string, clk clock.Clock, onChange func(broken bool)) (*Holder, error) {
	h := &Holder{path: filepath.Join(dir, FileName), clk: clk, onChange: onChange}
	snap, err := Load(dir)
	if err != nil {
		return nil, err
	}
	h.snap, h.id, h.checked = snap, statID(h.path), clk.Mono()
	return h, nil
}

func statID(path string) fileID {
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return fileID{missing: true}
	}
	return fileID{dev: uint64(st.Dev), ino: st.Ino, size: st.Size, mtime: st.Mtim.Nano()}
}

// Current is the snapshot to authenticate with; false while the file has been broken for more
// than StaleFor ("settings unavailable").
func (h *Holder) Current() (*Snapshot, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.clk.Mono()
	if now.Sub(h.checked) >= CheckEvery {
		h.checked = now
		h.reload(now)
	}
	if !h.brokenAt.IsZero() && now.Sub(h.brokenAt) > StaleFor {
		return nil, false
	}
	return h.snap, true
}

// Broken says whether the file failed its last reload (the alarm of /health).
func (h *Holder) Broken() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.brokenAt.IsZero()
}

func (h *Holder) reload(now clock.Mono) {
	id := statID(h.path)
	if id == h.id && h.brokenAt.IsZero() {
		return
	}
	h.id = id
	snap, err := h.read(id)
	if err != nil {
		if h.brokenAt.IsZero() {
			h.brokenAt = now
			h.notify(true)
		}
		return
	}
	wasBroken := !h.brokenAt.IsZero()
	h.snap, h.brokenAt = snap, clock.Mono{}
	if wasBroken {
		h.notify(false)
	}
}

func (h *Holder) read(id fileID) (*Snapshot, error) {
	if id.missing {
		return nil, os.ErrNotExist // a deleted file is a broken one, not an empty one
	}
	data, err := readFile(h.path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

func (h *Holder) notify(broken bool) {
	if h.onChange != nil {
		h.onChange(broken)
	}
}
