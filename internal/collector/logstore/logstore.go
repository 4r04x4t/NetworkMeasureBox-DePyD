//go:build !router

// Package logstore keeps the log lines native boxes send (brief S-13 7.3; B-1): one file per box
// and UTC day of receipt, logs/<box_uid>/<YYYYMMDD>.jsonl, one line each, mode 0600 in folders
// of mode 0700. Every path is opened through an os.Root on the logs folder, so no name can leave
// it, and a box id is checked by the strict rule before it is used as a name. Log lines are the
// one kind of data that is rotated out: at a cap the oldest day file goes first; today's file
// at its cap refuses.
package logstore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"nmb/internal/collector/wire"
)

// Folder is the logs folder inside the data folder.
const Folder = "logs"

const (
	dayLayout = "20060102"
	suffix    = ".jsonl"
	fileMode  = 0o600
	dirMode   = 0o700
)

// Caps of the log lines (brief 7.3 †; each an operator setting).
type Caps struct {
	PerDay int64 // one box's file of one day
	PerBox int64
	Total  int64 // all boxes together (--logs-max-bytes)
}

// DefaultCaps are the brief's defaults: 64 MiB per box and day, 512 MiB per box, 8 GiB in all.
func DefaultCaps() Caps { return Caps{PerDay: 64 << 20, PerBox: 512 << 20, Total: 8 << 30} }

// Quota is the token's share: the boxes bound to it and their cap together (0: none).
type Quota struct {
	Boxes []string
	Cap   int64
}

// Store is the open logs folder. Its methods are safe for concurrent use.
type Store struct {
	mu   sync.Mutex
	root *os.Root
	caps Caps
}

// ErrBoxID is a box id outside the strict rule: it is never used as a name.
var ErrBoxID = errors.New("logstore: box id outside the rule")

// Open opens or makes dataDir/logs (never through a link).
func Open(dataDir string, caps Caps) (*Store, error) {
	dir := filepath.Join(dataDir, Folder)
	if err := os.Mkdir(dir, dirMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("logstore: make folder: %w", err)
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil, errors.New("logstore: logs is not a folder")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("logstore: open folder: %w", err)
	}
	return &Store{root: root, caps: caps}, nil
}

// Close closes the folder.
func (s *Store) Close() error { return s.root.Close() }

// dayFile is one stored day of one box.
type dayFile struct {
	box  string
	name string // YYYYMMDD.jsonl
	size int64
}

// Append adds the lines to the box's file of day (UTC), each followed by "\n", after making
// room under the caps. The refusal is RefNone when they were written.
func (s *Store) Append(uid string, day time.Time, lines [][]byte, q Quota) (wire.Refusal, error) {
	if !wire.BoxUIDValid([]byte(uid)) {
		return wire.RefNone, ErrBoxID
	}
	var n int64
	for _, l := range lines {
		n += int64(len(l)) + 1
	}
	today := day.UTC().Format(dayLayout) + suffix
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.scan()
	if err != nil {
		return wire.RefNone, err
	}
	if ref, err := s.makeRoom(all, uid, today, n, q); ref != wire.RefNone || err != nil {
		return ref, err
	}
	return wire.RefNone, s.write(uid, today, lines)
}

// makeRoom deletes the oldest day files the caps need, never a file of today.
func (s *Store) makeRoom(all []dayFile, uid, today string, n int64, q Quota) (wire.Refusal, error) {
	if size(all, func(f dayFile) bool { return f.box == uid && f.name == today })+n > s.caps.PerDay {
		return wire.RefStorageBox, nil
	}
	steps := []struct {
		in    func(dayFile) bool
		limit int64
		ref   wire.Refusal
	}{
		{func(f dayFile) bool { return f.box == uid }, s.caps.PerBox, wire.RefStorageBox},
		{func(f dayFile) bool { return slices.Contains(q.Boxes, f.box) || f.box == uid }, q.Cap, wire.RefStorageToken},
		{func(dayFile) bool { return true }, s.caps.Total, wire.RefLogsFull},
	}
	for _, st := range steps {
		if st.limit <= 0 {
			continue
		}
		var err error
		for size(all, st.in)+n > st.limit {
			all, err = s.dropOldest(all, st.in, today)
			if errors.Is(err, errNothing) {
				return st.ref, nil
			}
			if err != nil {
				return wire.RefNone, err
			}
		}
	}
	return wire.RefNone, nil
}

var errNothing = errors.New("logstore: no older day file")

// dropOldest deletes the oldest file other than today's of the largest box among in.
func (s *Store) dropOldest(all []dayFile, in func(dayFile) bool, today string) ([]dayFile, error) {
	perBox := map[string]int64{}
	for _, f := range all {
		if in(f) && f.name != today {
			perBox[f.box] += f.size
		}
	}
	box, most := "", int64(-1)
	for b, sz := range perBox {
		if sz > most || sz == most && b < box {
			box, most = b, sz
		}
	}
	at := -1
	for i, f := range all {
		if f.box == box && f.name != today && (at < 0 || f.name < all[at].name) {
			at = i
		}
	}
	if at < 0 {
		return all, errNothing
	}
	if err := s.root.Remove(all[at].box + "/" + all[at].name); err != nil {
		return all, fmt.Errorf("logstore: delete: %w", err)
	}
	return slices.Delete(all, at, at+1), nil
}

func size(all []dayFile, in func(dayFile) bool) int64 {
	var n int64
	for _, f := range all {
		if in(f) {
			n += f.size
		}
	}
	return n
}

func (s *Store) write(uid, name string, lines [][]byte) error {
	if err := s.root.Mkdir(uid, dirMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("logstore: make box folder: %w", err)
	}
	f, err := s.root.OpenFile(uid+"/"+name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, fileMode)
	if err != nil {
		return fmt.Errorf("logstore: open: %w", err)
	}
	buf := make([]byte, 0, 64<<10)
	for _, l := range lines {
		buf = append(append(buf, l...), '\n')
	}
	if _, err := f.Write(buf); err != nil {
		_ = f.Close()
		return fmt.Errorf("logstore: write: %w", err)
	}
	return f.Close()
}

// scan lists every stored day file; a name outside the two rules is left alone and not counted.
func (s *Store) scan() ([]dayFile, error) {
	boxes, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("logstore: list: %w", err)
	}
	var all []dayFile
	for _, b := range boxes {
		if !b.IsDir() || !wire.BoxUIDValid([]byte(b.Name())) {
			continue
		}
		days, err := fs.ReadDir(s.root.FS(), b.Name())
		if err != nil {
			return nil, fmt.Errorf("logstore: list: %w", err)
		}
		for _, d := range days {
			if !dayName(d.Name()) || !d.Type().IsRegular() {
				continue
			}
			if fi, err := d.Info(); err == nil {
				all = append(all, dayFile{box: b.Name(), name: d.Name(), size: fi.Size()})
			}
		}
	}
	return all, nil
}

// dayName is YYYYMMDD.jsonl of a real date.
func dayName(n string) bool {
	d, ok := strings.CutSuffix(n, suffix)
	if !ok || len(d) != len(dayLayout) {
		return false
	}
	_, err := time.Parse(dayLayout, d)
	return err == nil
}

// Prune deletes the day files older than keepDays before now (UTC days; keepDays 0: none).
func (s *Store) Prune(now time.Time, keepDays int) (int, error) {
	if keepDays <= 0 {
		return 0, nil
	}
	cut := now.UTC().AddDate(0, 0, -keepDays).Format(dayLayout) + suffix
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.scan()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, f := range all {
		if f.name < cut {
			if err := s.root.Remove(f.box + "/" + f.name); err != nil {
				return n, fmt.Errorf("logstore: delete: %w", err)
			}
			n++
		}
	}
	return n, nil
}

// DeleteBox deletes every stored line of a box (box-delete).
func (s *Store) DeleteBox(uid string) error {
	if !wire.BoxUIDValid([]byte(uid)) {
		return ErrBoxID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.root.RemoveAll(uid); err != nil {
		return fmt.Errorf("logstore: delete box: %w", err)
	}
	return nil
}
