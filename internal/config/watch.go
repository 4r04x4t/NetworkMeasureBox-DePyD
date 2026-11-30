package config

import (
	"fmt"
	"golang.org/x/sys/unix"
	"time"
)

// The watcher of outside changes (brief 3.2 "External change", 5.3; O-F04-248, O-F04-251): the
// file identity (dev, ino, size, mtime_ns) every WatchPeriod, and at once on Reload (SIGHUP, a
// root report). A new inode is read and published when the identity before and after the read
// are equal; a change in place only after it stayed unchanged across one more poll; a file that
// is no longer the store's keeps the published values with status unreadable.

// WatchPeriod is the poll period.
const WatchPeriod = 5 * time.Second

// fileID is the identity of nmb.conf; ok is false when it is missing or cannot be seen.
type fileID struct {
	dev, ino uint64
	size     int64
	mtimeNs  int64
	kind     uint32 // the file type: a link or a FIFO put where the file was is a new file
	ok       bool
}

// stat reads the identity of name without following a link.
func (f *folder) stat(name string) fileID {
	var st unix.Stat_t
	if err := unix.Fstatat(f.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fileID{}
	}
	return fileID{dev: uint64(st.Dev), ino: uint64(st.Ino), size: int64(st.Size), mtimeNs: st.Mtim.Nano(), kind: st.Mode & unix.S_IFMT, ok: true} // #nosec G115 -- dev fits
}

// startWatch starts the poll on the clock; Close stops it.
func (s *Store) startWatch() {
	s.lastID = s.confDir.stat(FileName)
	tk := s.opts.Clock.NewTicker(WatchPeriod)
	done := make(chan struct{})
	s.stopWatch = func() { tk.Stop(); close(done) }
	go func() {
		for {
			select {
			case <-tk.C():
				s.Reload()
			case <-done:
				return
			}
		}
	}()
}

// Reload polls the file identity now (SIGHUP, the root component's report) and returns the
// published snapshot.
func (s *Store) Reload() *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.poll()
	return s.Snapshot()
}

// poll is one poll of the identity. The caller holds s.mu.
func (s *Store) poll() {
	if s.closed {
		return
	}
	if s.viaRoot() {
		s.pollRoot()
		return
	}
	id := s.confDir.stat(FileName)
	switch {
	case id == s.lastID:
		s.inplace = fileID{}
		return
	case id.ok && s.lastID.ok && id.ino == s.lastID.ino && id.dev == s.lastID.dev && id.kind == s.lastID.kind && id != s.inplace:
		s.inplace = id // a write in place: wait one more poll
		return
	}
	r := s.read()
	if after := s.confDir.stat(FileName); after != id {
		return // changed during the read: the next poll tries again
	}
	if !s.acceptFewer(r, idText(id)) {
		return
	}
	s.lastID, s.inplace = id, fileID{}
	s.publishOutside(r)
}

// publishOutside publishes an outside change: a readable file as outside input; an unreadable
// one keeps the published values with status unreadable and its reason (O-F04-251).
func (s *Store) publishOutside(r reading) {
	if r.state != StateUnreadable {
		old := s.Snapshot()
		snap := s.publish(r)
		s.emit("config_reloaded", "", nil)
		s.notify(snap.ID(), changedValues(old.values, snap.values), "outside")
		return
	}
	old := s.Snapshot()
	snap := *old
	snap.id = SnapshotID{Run: s.run, Counter: s.counter.Add(1)}
	snap.state, snap.reason = StateUnreadable, string(r.reason)
	s.snap.Store(&snap)
	s.emit("config_unreadable", "", []string{string(r.reason)})
}

// noteWritten records the identity of the file the store itself wrote.
func (s *Store) noteWritten() {
	s.lastID, s.inplace = s.confDir.stat(FileName), fileID{}
}

// changedValues are the names whose values differ between two value maps.
func changedValues(a, b Values) []string {
	var out []string
	for k, v := range b {
		if a[k] != v {
			out = append(out, k)
		}
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}

// idText is a file identity as text (for the "fewer keys" rule).
func idText(id fileID) string {
	return fmt.Sprintf("%d:%d:%d:%d:%d", id.dev, id.ino, id.size, id.mtimeNs, id.kind)
}
