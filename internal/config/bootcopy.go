package config

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"syscall"
	"time"

	"nmb/internal/config/ini"
	"nmb/internal/config/mask"
)

// The boot copy on the store's side (F-04a 3.7 point 4, 3.8.2; brief 3.3, 5.3; B17, B19): the
// sync request after saves (debounced, only when the masked text changed), the take-over of the
// lines a person edited, and keeping an unreadable file aside before Reset or a whole restore.

// BootCopyDebounce is the least time between two sync requests (3.7 point 4).
const BootCopyDebounce = 30 * time.Second

// ErrBootCopyEdited is boot-copy-sync's answer when the copy was edited while the box runs: it
// is not overwritten (F-04a 3.7 point 4).
var ErrBootCopyEdited = errors.New("config: the boot copy was edited while the box runs")

// BootCopyAnswer is the root component's boot-copy-import: whether the copy was edited, its
// text, and the text the box last wrote there (B17).
type BootCopyAnswer struct {
	Edited      bool
	Text        []byte
	LastWritten []byte
	IniIgnored  bool // P-06 found a Python nmb.ini drive file and left it alone (O-F04-172)
}

// requestSync schedules one boot-copy-sync request when the masked text differs from the one
// last synced; several saves within BootCopyDebounce give one request. The caller holds s.mu.
func (s *Store) requestSync(text []byte) {
	if s.opts.BootCopySync == nil {
		return
	}
	if sha256.Sum256(mask.Mask(text)) == s.syncedSum || s.syncPending {
		return
	}
	s.syncPending = true
	s.opts.Clock.AfterFunc(BootCopyDebounce, s.runSync)
}

// runSync asks the root component to rewrite the copy from the file it reads itself.
func (s *Store) runSync() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncPending = false
	if s.closed {
		return
	}
	cur := s.read()
	if cur.state != StateOK {
		return
	}
	if err := s.opts.BootCopySync(context.Background()); err != nil {
		if errors.Is(err, ErrBootCopyEdited) {
			s.copyEdited = true // kept and reported; taken over at the next start or on request
			s.emit("config_boot_copy_edited", ChannelBootCopy, nil)
			return
		}
		s.emit("config_boot_copy_failed", ChannelBootCopy, nil)
		return
	}
	s.syncedSum = sha256.Sum256(mask.Mask(cur.text))
}

// TakeOverBootCopy applies an edited boot copy: at the start-up step, and when the owner asks
// (Web UI, nmb-cli; B15). Only the key lines the person edited, compared with the copy the box
// last wrote, are imported, so a newer API change of another key is not set back (B17).
func (s *Store) TakeOverBootCopy(ctx context.Context) (ImportResult, error) {
	if s.opts.BootCopy == nil {
		return ImportResult{}, nil
	}
	ans, err := s.opts.BootCopy(ctx)
	if err == nil {
		s.mu.Lock()
		s.iniIgnored = ans.IniIgnored
		s.mu.Unlock()
	}
	if err != nil || !ans.Edited {
		return ImportResult{}, err
	}
	res, err := s.ImportPartial(ctx, editedLines(ans.Text, ans.LastWritten), ChannelBootCopy)
	if err != nil {
		s.emit("config_invalid", ChannelBootCopy, nil)
		return res, err
	}
	if names := refusedNames(res); len(names) > 0 {
		s.emit("config_import_refused", ChannelBootCopy, names)
	}
	return res, nil
}

func (s *Store) takeOverBootCopy(ctx context.Context) { _, _ = s.TakeOverBootCopy(ctx) }

func refusedNames(res ImportResult) []string {
	names := make([]string, 0, len(res.Refused))
	for _, is := range res.Refused {
		names = append(names, is.Key)
	}
	return names
}

// editedLines keeps the key lines of text whose value differs from last (or that last lacks),
// under their section headers. Without a last copy every line counts as edited.
func editedLines(text, last []byte) []byte {
	if len(last) == 0 {
		return text
	}
	prev := ini.Parse(last)
	var b strings.Builder
	for _, e := range ini.Parse(text).Entries() {
		if e.Kind != ini.KindOption {
			continue
		}
		if o, ok := prev.Get(e.Section, e.Key); ok && o.Value == e.Value {
			continue
		}
		b.WriteString("[" + e.Section + "]\n" + e.Key + " = " + e.Value + "\n")
	}
	return []byte(b.String())
}

// rawRead reads an unreadable nmb.conf as it is, without following a link and without blocking
// on a FIFO: the bytes of a regular file of at most MaxFileBytes, else nil (B19).
func (f *folder) rawRead(name string) []byte {
	fd, err := syscall.Openat(f.fd, name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = syscall.Close(fd) }()
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Size > MaxFileBytes {
		return nil
	}
	buf := make([]byte, st.Size)
	n, err := syscall.Read(fd, buf)
	if err != nil {
		return nil
	}
	return buf[:n]
}

// keepUnreadable keeps an unreadable file as the version "unreadable" before it is replaced
// (B19; F-04a 3.4.2): its bytes when it is a regular file within the limit, else an empty
// record of it (a link is never followed). It returns the version name.
func (s *Store) keepUnreadable() string {
	name, err := s.keepVersion(s.confDir.rawRead(FileName), reasonUnreadable)
	if err != nil {
		return ""
	}
	return name
}

const reasonUnreadable = "unreadable"

// bootCopyState is the status boot_copy: none without a boot partition (the wiring hands no
// sync, F-04a 3.7 point 1, O-F04-012), pending while a request waits, else synced. The caller
// holds s.mu.
func (s *Store) bootCopyState() string {
	switch {
	case s.opts.BootCopySync == nil:
		return "none"
	case s.copyEdited:
		return "edited"
	case s.syncPending:
		return "pending"
	}
	return "synced"
}
