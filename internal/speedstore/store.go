package speedstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netx"
	"nmb/internal/statefile"
)

// Where the rows and the counters are (status codes).
const (
	PlaceMemory = "memory" // in nmbd's memory only: lost when it stops (no file in the run tmpfs, F2)
	PlaceUSB    = "usb"    // on the mounted data stick
)

// Error codes the store reports (status codes; never a path or a system text).
const (
	CodeStickWrite    = "stick_write_failed"
	CodeStickUsage    = "stick_usage_unreadable"
	usageName         = "usage.json"
	usageMaxBytes     = 4 << 10
	defaultPeriodKind = "month"
	defaultResetDay   = 1
)

// Options is everything a Store uses.
type Options struct {
	Clock clock.Clock
	// Stick opens the stick's folder (Mount.Open) or says ErrNotMounted; nil: no stick ever.
	Stick     func() (*statefile.Dir, error)
	StickRule statefile.FileRule
	// Period is the [data_cap] period of the counters; nil: a month from day 1 (the default).
	Period func() Period
	// Synced is the kernel's clock-sync state (routerd.ClockSynced; round 3 B1): before it says
	// synced, the wall clock may be sysfixtime's stale boot time and counts into no window. A
	// state not known is not synced. nil: the wall clock is taken as set from syncedFloor on (a
	// board with a clock that keeps time, the tests).
	Synced func() (synced, known bool)
}

// Store keeps the rows and the counters. Its methods may be called from several goroutines.
type Store struct {
	mu      sync.Mutex
	o       Options
	mem     *memRing
	usb     *ring
	usbDir  *statefile.Dir
	nextID  int64 // the id of the next row: only ever grows (F1)
	usage   Usage
	usageAt string
	errs    map[string]bool
	// memSince is when the counters in memory began (Open, or the detach of the stick): a window
	// that began before it was not counted whole (package M-04a, B1). Zero: not yet known (the
	// clock was not synced then); at the first synced clock it is that wall time less the
	// monotonic time since memMono (round 3: never a wall time from before the sync).
	memSince time.Time
	memMono  clock.Mono
	// lastRun is the ts of the newest row that is not skipped (lastrun.go); 0: none known.
	lastRun int64
	// last is Snapshot's last answer, read without s.mu (DIAG-1 round 2).
	last atomic.Pointer[snapshot]
	// sealed: the stop has begun and no write to the stick starts any more (Seal; set and read
	// without s.mu, which a write to a hanging stick holds).
	sealed atomic.Bool
}

// Open makes the store and opens the stick when it is mounted. It writes no file anywhere but
// on the stick.
func Open(o Options) (*Store, error) {
	if o.Clock == nil {
		return nil, errors.New("speedstore: missing dependency")
	}
	s := &Store{o: o, mem: newMemRing(memBytes), nextID: 1, usageAt: PlaceMemory, errs: map[string]bool{}}
	s.startMemory()
	s.Check()
	return s, nil
}

func (s *Store) ruleStick(n int64) statefile.FileRule {
	r := s.o.StickRule
	r.MaxBytes = n
	return r
}

func (s *Store) period() Period {
	if s.o.Period == nil {
		return Period{Kind: defaultPeriodKind, ResetDay: defaultResetDay}
	}
	return s.o.Period()
}

// Append checks the row, gives it the next id, keeps it in memory and, while the stick is
// mounted (looked at again just before), appends it to the stick's ring. It returns the id.
func (s *Store) Append(row Row) (int64, error) {
	if err := row.Prepare(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row.ID = s.nextID
	line, err := encodeLine(row)
	if err != nil {
		return 0, err
	}
	s.nextID++
	s.mem.add(row, len(line))
	s.noteRun(row)
	if s.usb != nil && s.stickHere() {
		if s.usb.add(row.ID, line) != nil {
			s.detach(true)
		}
	}
	return row.ID, nil
}

// stickHere looks at the mount once more (D7: before each write to the stick); a stick that is
// gone is forgotten.
func (s *Store) stickHere() bool {
	if s.sealed.Load() {
		return false
	}
	dir, err := s.o.Stick()
	if err != nil {
		s.detach(false)
		return false
	}
	_ = dir.Close()
	// the look itself may have waited on a stick that hangs: the stop may have come meanwhile
	return !s.sealed.Load()
}

// encodeLine is the row's JSON line, at most maxLineBytes with its newline.
func encodeLine(row Row) ([]byte, error) {
	b, err := json.Marshal(row)
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	if len(b) > maxLineBytes {
		return nil, fmt.Errorf("%w: line of %d bytes over %d", ErrBadRow, len(b), maxLineBytes)
	}
	return b, nil
}

// detach forgets the stick (gone, or a write failed: read-only, full). Memory goes on alone until
// Check finds it again; the counters start afresh in memory (the stick keeps what it has, and
// what memory counts meanwhile is added to it when it is back).
func (s *Store) detach(failed bool) {
	if s.usb != nil {
		s.usb.close()
	}
	if s.usbDir != nil {
		_ = s.usbDir.Close()
	}
	s.usb, s.usbDir = nil, nil
	if failed {
		s.errs[CodeStickWrite] = true
	}
	if s.usageAt == PlaceUSB {
		s.usage, s.usageAt = Usage{}, PlaceMemory
		s.startMemory()
	}
}

// AddUsage counts bytes a speed test moved over link (an interface name), and writes the
// counters to the stick when they live there.
func (s *Store) AddUsage(link string, bytes int64) error {
	if bytes < 0 || !netx.ValidLink(link) {
		return errors.New("speedstore: bad usage")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Clock.Wall()
	s.noteSync(now)
	if s.usageAt == PlaceUSB && s.stickHere() {
		s.usage.add(link, bytes, now, s.period())
		err := writeUsage(s.usbDir, s.ruleStick(usageMaxBytes), s.usage)
		if err == nil {
			return nil
		}
		// The stick keeps what it had; this add stays in memory and is added to the stick's
		// file when it is back (Check).
		s.detach(true)
		s.usage.add(link, bytes, now, s.period())
		return err
	}
	s.usage.add(link, bytes, now, s.period())
	return nil
}

func readUsage(dir *statefile.Dir, rule statefile.FileRule) (Usage, error) {
	var u Usage
	err := dir.ReadJSON(usageName, rule, &u)
	if statefile.ReasonOf(err) == statefile.ReasonMissing {
		return Usage{}, nil
	}
	if err != nil {
		return Usage{}, err
	}
	if !u.valid() {
		return Usage{}, fmt.Errorf("speedstore: %s is not of its format", usageName)
	}
	return u, nil
}

func writeUsage(dir *statefile.Dir, rule statefile.FileRule, u Usage) error {
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	return dir.WriteAtomic(usageName, append(b, '\n'), rule)
}

// Seal ends the writes to the stick (fault KF-0508): it never waits, also not on a write that
// holds the store's lock on a stick that hangs. No write starts after it: every later Append and
// AddUsage, and one that was still looking at the mount, keeps its row or count in memory only,
// Check opens no stick, and Facts and Rows say memory. A write that has passed its look at the
// mount is not stopped: Close waits for it, and when the stick hangs inside it, it ends whenever
// the stick answers (usage.json is replaced by a rename, so until then only a temporary file is
// there; the next opening of the stick removes one that was left). The daemon calls Seal at its
// stop before it waits for Close with a bound: Close seals too, but only once it has the lock.
func (s *Store) Seal() { s.sealed.Store(true) }

// Close seals the store and closes the stick's ring and folder.
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Seal()
	if s.usb != nil {
		s.usb.close()
	}
	if s.usbDir != nil {
		_ = s.usbDir.Close()
	}
	s.usb, s.usbDir = nil, nil
}
