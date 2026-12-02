// Package config is the store of nmb.conf (package C-01; F-04a 3.1-3.4, 3.10): it loads the
// file with the tolerant reader, types every value, gives defaults, and saves one change set at
// a time under the shared lock through its own temporary file, keeping the previous file as a
// version. It reads no environment variable and no flag; every path comes from the caller's
// path table (F-04d 4.9.6).
package config

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"

	nmbclock "nmb/internal/clock"
	"nmb/internal/config/bridgemode"
	"nmb/internal/config/ini"
	"nmb/internal/config/mask"
	"nmb/internal/config/schema"
	"nmb/internal/identity"
	"nmb/internal/statefile"
)

// File names below the folders of the path table (register rows CONFIG/nmb.conf, its lock,
// STATE/config/backups/; F-04c 3.9.3).
const (
	FileName = "nmb.conf"
	LockName = "nmb.conf.lock"
	// QueueName is the turnstile of the store's savers in front of LockName (fair waiting).
	QueueName = "nmb.conf.queue"
	// MaxFileBytes is the largest nmb.conf the store reads (F-04a 3.4.2).
	MaxFileBytes = 1 << 20
	fileMode     = 0o640
	versionMode  = 0o600
	lockMode     = 0o660
	runIDBytes   = 16
)

// State of the file at the last load (F-04a 3.14).
type State string

// The states.
const (
	StateOK         State = "ok"
	StateMissing    State = "missing"
	StateUnreadable State = "unreadable"
)

// Options are what the wiring (P-10) hands the store: the folders from the path table, the
// store's own user and the file's group, the clock and the key table.
type Options struct {
	ConfigDir    string            // the CONFIG root (Paths.Root("CONFIG"))
	ConfigRule   statefile.DirRule // what that folder must be
	VersionsDir  string            // STATE/config/backups
	VersionsRule statefile.DirRule // what that folder must be
	UID          uint32            // the store's own user: owner of the file it writes
	GID          int64             // the file's group (nmb-conf or nmb-confread)
	LockOwners   []uint32          // owners a lock file may have (the store's user; Python's in a bridge)
	Clock        nmbclock.Clock    // every wait and every version time
	Table        *schema.Table     // the key table
	Origin       Origin            // who wrote the file: the user agent rule (F-04a 3.5.8)
	MaxVersions  int               // versions kept (0: DefaultMaxVersions)
	Events       func(Event)       // optional: one call per save (names and codes only)
	Ops          statefile.Ops     // optional: the system calls (nil: the real ones; a test records them)
	PendingDir   string            // optional: STATE/config, the folder of pending.json (timed confirm)
	PendingRule  statefile.DirRule // what that folder must be
	Startup      bool              // nmbd's start-up step: a pending change of an earlier run is reverted (C01-R07)
	// BootCopy is the root component's boot-copy-import (F-04a 3.8.2): whether the copy was
	// edited and its text. Asked at the start-up step only; nil: no boot copy.
	BootCopy func(context.Context) (BootCopyAnswer, error)
	// BootCopySync is the root component's boot-copy-sync (F-04a 3.7 point 2): it reads the file
	// itself and rewrites the copy; nil: no boot partition.
	BootCopySync func(context.Context) error
	// Bridge gathers the facts of the migration's mixed states (brief 3.8); nil: a native box.
	Bridge func() bridgemode.Facts
	// Identity reads and writes the box id files (brief 3.5); nil: no box id step.
	Identity identity.Files
	// Restart restarts a component after a save of a key with apply restart:<c> (P-10's
	// service control); nil: every restart is reported failed.
	Restart func(component string) error
	// BridgeRead is the root component's bridge-config-read (F-04d 4.10.4): in the Python-writes
	// state the store reads nmb.conf only through it.
	BridgeRead func(ctx context.Context, ifChangedFrom string) (BridgeText, error)
	// Trust is N-02's netd.trust_migrated for the uplink-trust fold of the migration save.
	Trust TrustSource
	// Version is the store's own version text (the agent line for Python, brief 3.9).
	Version string
}

// KeyInfo is one key as Schema shows it to forms and the manual (F-04a 4.1).
type KeyInfo struct {
	Name, Type, Default, Class, Doc string
	Writers                         []string
	NotSet                          bool // the default 0 means "not set": no form pre-fills it (REQ-CL-0203)
}

// DefaultMaxVersions is the number of versions kept (brief 5.6: at most 200 files).
const DefaultMaxVersions = 200

// Event is what a save reports (F-04c kinds config_saved, config_invalid): names only.
type Event struct {
	Kind     string
	Channel  string
	Keys     []string
	Severity string
}

// SnapshotID names a published snapshot: the store's run and a counter (O-F04-013).
type SnapshotID struct {
	Run     string
	Counter uint64
}

// Store is the one owner of nmb.conf in a process.
type Store struct {
	opts     Options
	conf     *statefile.Dir
	versions *statefile.Dir
	confDir  *folder
	verDir   *folder
	run      string
	counter  atomic.Uint64
	mu       sync.Mutex // one save at a time in this process
	// applyEdits applies a change set to the file text (ini's line editor; a test may replace
	// it to prove the read-back check).
	applyEdits  func([]byte, []ini.Edit) ([]byte, bool)
	snap        atomic.Pointer[Snapshot]
	abandoned   atomic.Int32 // lock waiters left behind by timed-out saves (at most one)
	pendDir     *statefile.Dir
	pend        *pendingRecord // the pending timed change (guarded by mu)
	stopTimer   func() bool
	lastID      fileID // the identity last published or written (guarded by mu)
	inplace     fileID // a changed identity of the same inode, waiting one poll
	stopWatch   func()
	stopBridge  func()
	boxID       identity.Result
	lastApply   []ApplyOutcome // the outcomes of the last save (guarded by mu)
	subMu       sync.Mutex
	groups      func() ([]int, error) // the store's groups (ownGroups; a test sets it)
	iniIgnored  bool                  // status boot_copy_ini_ignored (guarded by mu)
	copyEdited  bool                  // boot-copy-sync found the copy edited (guarded by mu)
	syncPending bool                  // a boot-copy-sync request is scheduled (guarded by mu)
	syncedSum   [32]byte              // SHA-256 of the masked text last synced
	rootID      string                // the identity bridge-config-read gave last (guarded by mu)
	fewer       string                // an identity with fewer keys, waiting one poll (guarded by mu)
	subs        []*Subscription
	mode        atomic.Pointer[bridgemode.Mode]
	derived     struct {
		sum [32]byte
		phc string
	} // the derived admin hash (guarded by mu)
	closed     bool
	restoreIDs map[string]nmbclock.Mono // BeginRestore's ids (guarded by mu; memory only, B16)
}

// Open opens the folders, loads the file and publishes the first snapshot. Loading never
// writes (F04a-R03).
func Open(opts Options) (*Store, error) {
	if opts.Clock == nil || opts.Table == nil {
		return nil, errors.New("config: Open needs a clock and the key table")
	}
	if opts.MaxVersions <= 0 {
		opts.MaxVersions = DefaultMaxVersions
	}
	if len(opts.LockOwners) == 0 {
		opts.LockOwners = []uint32{opts.UID}
	}
	s := &Store{opts: opts, groups: ownGroups, applyEdits: func(text []byte, edits []ini.Edit) ([]byte, bool) {
		return ini.Parse(text).Apply(edits)
	}}
	var rnd [runIDBytes]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, fmt.Errorf("config: run id: %w", err)
	}
	s.run = hex.EncodeToString(rnd[:])
	s.setMode(s.decideMode())
	if err := s.openFolders(); err != nil {
		s.closeFolders()
		return nil, err
	}
	if first := s.read(); first.state == StateOK {
		s.syncedSum = sha256.Sum256(mask.Mask(first.text))
		s.publish(first)
	} else {
		s.publish(first)
	}
	s.resolveBoxID()
	if opts.Startup && s.Mode().Writes {
		s.startUp()
	}
	s.mu.Lock()
	s.startWatch()
	s.startBridgeCheck()
	s.mu.Unlock()
	return s, nil
}

// openFolders opens both folders. Both are persistent whatever the wiring says: a save is done
// only after the folder's fsync (REQ-RM-1176).
// startUp is nmbd's start-up step (brief 5.3, C01-R07): revert a pending timed change, then take
// over an edited boot copy.
func (s *Store) startUp() {
	if s.pendDir != nil {
		s.startPending()
	}
	if s.opts.BootCopy != nil {
		s.takeOverBootCopy(context.Background())
	}
	s.migrationSave(context.Background())
	s.agentForward(context.Background())
}

func (s *Store) openFolders() error {
	var err error
	ops := s.opts.Ops
	if ops == nil {
		ops = statefile.SystemOps()
	}
	confRule, verRule := s.opts.ConfigRule, s.opts.VersionsRule
	confRule.Persistent, verRule.Persistent = true, true
	if s.conf, err = statefile.OpenRootWith(ops, "CONFIG", s.opts.ConfigDir, confRule); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if s.versions, err = statefile.OpenRootWith(ops, "STATE/config/backups", s.opts.VersionsDir, verRule); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if s.opts.PendingDir != "" {
		pendRule := s.opts.PendingRule
		pendRule.Persistent = true
		if s.pendDir, err = statefile.OpenRootWith(ops, "STATE/config", s.opts.PendingDir, pendRule); err != nil {
			return fmt.Errorf("config: %w", err)
		}
	}
	if s.confDir, err = openFolder(s.opts.ConfigDir, s.opts.ConfigRule.UID); err != nil {
		return err
	}
	s.verDir, err = openFolder(s.opts.VersionsDir, s.opts.VersionsRule.UID)
	return err
}

func (s *Store) closeFolders() {
	if s.stopTimer != nil {
		s.stopTimer()
		s.stopTimer = nil
	}
	for _, d := range []*statefile.Dir{s.conf, s.versions, s.pendDir} {
		if d != nil {
			_ = d.Close()
		}
	}
	for _, f := range []*folder{s.confDir, s.verDir} {
		if f != nil {
			_ = f.close()
		}
	}
}

// Close releases the folders. Saves in progress finish first.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.stopWatch != nil {
		s.stopWatch()
	}
	if s.stopBridge != nil {
		s.stopBridge()
	}
	s.closeFolders()
	return nil
}

// fileRule is the reading and writing rule of nmb.conf.
func (s *Store) fileRule() statefile.FileRule {
	return statefile.FileRule{UID: s.opts.UID, GID: s.opts.GID, Mode: fileMode, MaxBytes: MaxFileBytes, AbsentNormal: true}
}

// reading is one read of the file with its state.
type reading struct {
	text   []byte
	state  State
	reason statefile.Reason
}

// read reads the file with the reading rules (F-04a 3.4.2): missing, or unreadable with the
// reason (a link, two links, another owner, over 1 MiB, an I/O error).
func (s *Store) read() reading {
	if s.viaRoot() {
		r, id, _ := s.readViaRoot("")
		s.rootID = id
		return r
	}
	text, err := s.conf.Read(FileName, s.fileRule())
	switch reason := statefile.ReasonOf(err); {
	case err == nil:
		return reading{text: text, state: StateOK}
	case reason == statefile.ReasonMissing:
		return reading{state: StateMissing}
	default:
		if reason == "" {
			reason = statefile.ReasonIO
		}
		return reading{state: StateUnreadable, reason: reason}
	}
}

// publish loads a reading and makes it the current snapshot.
func (s *Store) publish(r reading) *Snapshot {
	snap := &Snapshot{
		id:     SnapshotID{Run: s.run, Counter: s.counter.Add(1)},
		state:  r.state,
		reason: string(r.reason),
		table:  s.opts.Table,
	}
	switch r.state {
	case StateOK:
		l := load(s.opts.Table, r.text, s.opts.Origin)
		l.loadRules(s.opts.Table)
		snap.contractUnconfirmed = l.contractUnconfirmed
		snap.values, snap.issues, snap.userAgentIgnored = l.values, l.issues, l.userAgentIgnored
		snap.fileKeys = fileKeys(r.text)
		s.derivedAdminHash(l.doc, snap.values)
	case StateMissing:
		snap.values = defaults(s.opts.Table, false)
	default:
		snap.values = defaults(s.opts.Table, true)
	}
	s.snap.Store(snap)
	return snap
}

// Snapshot returns the current snapshot; readers never lock.
func (s *Store) Snapshot() *Snapshot { return s.snap.Load() }

// ownGroups are the process's effective group and its supplementary groups.
func ownGroups() ([]int, error) {
	gs, err := syscall.Getgroups()
	return append(gs, syscall.Getegid()), err
}
