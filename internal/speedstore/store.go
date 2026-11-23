package speedstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"nmb/internal/clock"
	"nmb/internal/statefile"
)

// Where the rows and the counters are (status codes).
const (
	PlaceRAM = "ram"
	PlaceUSB = "usb"
)

// Error codes the store reports (status codes; never a path or a system text).
const (
	CodeStickWrite     = "stick_write_failed"
	CodeStickUsage     = "stick_usage_unreadable"
	CodeRunWrite       = "results_write_failed"
	usageName          = "usage.json"
	usageMaxBytes      = 4 << 10
	defaultPeriodKind  = "month"
	defaultResetDay    = 1
	errAppendNoStorage = "speedstore: the row was written nowhere"
)

// Options is everything a Store uses.
type Options struct {
	Clock clock.Clock
	// Run is the daemon's run folder (checked and locked by the daemon); RunRule the rule of
	// its files (owner, group, mode; MaxBytes is set per file here).
	Run     *statefile.Dir
	RunRule statefile.FileRule
	// Stick opens the stick's folder (Mount.Open) or says ErrNotMounted; nil: no stick ever.
	Stick     func() (*statefile.Dir, error)
	StickRule statefile.FileRule
	// Period is the [data_cap] period of the counters; nil: a month from day 1 (the default).
	Period func() Period
}

// Store keeps the rows and the counters. Its methods may be called from several goroutines.
type Store struct {
	mu      sync.Mutex
	o       Options
	ram     *ring
	usb     *ring
	usbDir  *statefile.Dir
	usage   Usage
	usageAt string
	errs    map[string]bool
}

// Open opens the run folder's ring, the counters of this boot, and the stick when it is mounted.
func Open(o Options) (*Store, error) {
	if o.Clock == nil || o.Run == nil {
		return nil, errors.New("speedstore: missing dependency")
	}
	ram, err := openRing(o.Run, o.RunRule, RAMGeometry())
	if err != nil {
		return nil, fmt.Errorf("speedstore: run folder ring: %w", err)
	}
	s := &Store{o: o, ram: ram, usageAt: PlaceRAM, errs: map[string]bool{}}
	s.usage, _ = readUsage(o.Run, s.ruleRun(usageMaxBytes))
	s.Check()
	return s, nil
}

func (s *Store) ruleRun(n int64) statefile.FileRule {
	r := s.o.RunRule
	r.MaxBytes = n
	return r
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

// Append checks the row, gives it the next id and appends it to the run folder's ring and, when
// mounted, to the stick's. It returns the id.
func (s *Store) Append(row Row) (int64, error) {
	if err := row.Prepare(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row.ID = s.nextID()
	line, err := encodeLine(row)
	if err != nil {
		return 0, err
	}
	ramErr := s.ram.add(row.ID, line)
	s.setErr(CodeRunWrite, ramErr != nil)
	usbOK := false
	if s.usb != nil {
		usbOK = s.usb.add(row.ID, line) == nil
		if !usbOK {
			s.detach()
		}
	}
	if ramErr != nil && !usbOK {
		return 0, fmt.Errorf("%s: %w", errAppendNoStorage, ramErr)
	}
	return row.ID, nil
}

func (s *Store) nextID() int64 {
	last := s.ram.lastID()
	if s.usb != nil {
		last = max(last, s.usb.lastID())
	}
	return last + 1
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

func (s *Store) setErr(code string, on bool) {
	if on {
		s.errs[code] = true
		return
	}
	delete(s.errs, code)
}

// detach forgets the stick after a failed write (removed, read-only, full): the run folder goes
// on alone until Check finds it again. The counters move to the run folder from the next add.
func (s *Store) detach() {
	if s.usb != nil {
		s.usb.close()
	}
	if s.usbDir != nil {
		_ = s.usbDir.Close()
	}
	s.usb, s.usbDir = nil, nil
	s.errs[CodeStickWrite] = true
	if s.usageAt == PlaceUSB {
		s.usage, s.usageAt = Usage{}, PlaceRAM
	}
}

// AddUsage counts bytes a speed test moved over link, and writes the counters where they live.
func (s *Store) AddUsage(link string, bytes int64) error {
	if bytes < 0 || link == "" {
		return errors.New("speedstore: bad usage")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Clock.Wall()
	s.usage.add(link, bytes, now, s.period())
	if s.usageAt == PlaceUSB {
		if writeUsage(s.usbDir, s.ruleStick(usageMaxBytes), s.usage) == nil {
			return nil
		}
		// The stick keeps what it had; this add goes to the run folder, and is added to the
		// stick's file when it is back (Check).
		s.detach()
		s.usage.add(link, bytes, now, s.period())
	}
	return writeUsage(s.o.Run, s.ruleRun(usageMaxBytes), s.usage)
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

// Close closes the rings and the stick's folder (the run folder is the daemon's).
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ram.close()
	if s.usb != nil {
		s.usb.close()
	}
	if s.usbDir != nil {
		_ = s.usbDir.Close()
	}
	s.usb, s.usbDir = nil, nil
}
