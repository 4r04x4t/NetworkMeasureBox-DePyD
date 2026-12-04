//go:build !router

package server

import (
	"net/http"
	"sync"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/collector/wire"
	obslog "nmb/internal/obs/log"
)

// Free space of the data folder (brief 5.8): below a tenth of the file system or below 1 GiB the
// box routes answer 503 "storage full" with Retry-After 900; nothing stored is deleted to make
// room. The figure is read at most every spaceEvery; the log says it at most once an hour.
const (
	minFreeBytes = 1 << 30
	minFreeTenth = 10
	spaceEvery   = 10 * time.Second
	spaceLogGap  = time.Hour
	retrySpace   = "900"
	evSpace      = "collector_storage_full"
)

// Space reads the free and total bytes of the data folder's file system.
type Space func() (free, total uint64, err error)

// StatSpace is Space for a folder through statfs.
func StatSpace(dir string) Space {
	return func() (uint64, uint64, error) {
		var st syscall.Statfs_t
		if err := syscall.Statfs(dir, &st); err != nil {
			return 0, 0, err
		}
		bs := uint64(st.Bsize) // #nosec G115 -- a block size is positive
		return st.Bavail * bs, st.Blocks * bs, nil
	}
}

type spaceCheck struct {
	mu       sync.Mutex
	read     Space
	at       clock.Mono
	low      bool
	loggedAt clock.Mono
	logged   bool
}

// lowSpace says whether the data folder is short of room now (an unreadable figure is not).
func (s *Server) lowSpace() bool {
	c := &s.space
	if c.read == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := s.o.Clock.Mono()
	if c.at.IsZero() || now.Sub(c.at) >= spaceEvery {
		free, total, err := c.read()
		c.at, c.low = now, err == nil && (free < minFreeBytes || free < total/minFreeTenth)
	}
	if c.low && (!c.logged || now.Sub(c.loggedAt) >= spaceLogGap) {
		c.logged, c.loggedAt = true, now
		s.o.Log.Warn(evSpace, "the data folder is short of free space: uploads are refused with 503")
	}
	return c.low
}

// refuseSpace answers 503 storage full after the body was read.
func (s *Server) refuseSpace(w http.ResponseWriter) {
	s.o.Log.Debug(evRefused, "request refused", obslog.Code("refusal", wire.RefStorageFull.Code()))
	s.answer(w, wire.RefStorageFull.Status(), wire.AppendRefusal(nil, wire.RefStorageFull), retrySpace)
}
