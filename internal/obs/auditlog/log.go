// Package auditlog is the box's maintenance audit chain (package AUDIT-2, the P-05 part; F-04c
// 3.8.1, 3.8.2; brief S-13 7.1, B-1): JSON lines in numbered segments <n>.jsonl of one folder
// (0700, files 0600), each record linked to the one before by the hash rule of
// wire.SealAudit, and the 128-bit id of the chain in the file "chain" beside the segments. The
// id is made once when a chain starts: on a fresh install (no chain file) or when the stored
// chain cannot be read or does not link. The segments of the chain it replaces are kept as
// old-<n>.jsonl (one earlier chain), so a broken chain is still there to look at.
//
// Every record is handed to the remote sink in the same step as it is appended (F-04c 3.8.3
// point 2); maintenance mode (mode.go) starts only after the collector confirmed a check record.
package auditlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"sync"
	"sync/atomic"

	"nmb/internal/clock"
	"nmb/internal/collector/wire"
	"nmb/internal/obs/remote"
)

// Limits of the chain (F-04c 3.8.1, 3.8.2).
const (
	SegmentMax = 4 << 20  // a new segment starts past this size
	KeepMax    = 16 << 20 // all segments together; the oldest is dropped past it
	LineMax    = 16 << 10 // one record
	chainFile  = "chain"
	segSuffix  = ".jsonl"
	oldPrefix  = "old-"
	fileMode   = 0o600
	dirMode    = 0o700
)

// Actions of the records this package writes itself (F-04c 3.8.1).
const (
	ActionCheck          = "check"
	ActionSegmentStart   = "segment_start"
	ActionMaintenanceOn  = "maintenance_on"
	ActionMaintenanceOff = "maintenance_off"
)

// Errors of the chain.
var (
	ErrEntry  = errors.New("auditlog: record not valid")
	ErrClosed = errors.New("auditlog: closed")
)

// Remote is the part of the remote sink the chain needs (internal/obs/remote.Sink).
type Remote interface {
	AuditEnqueue(seq int64, line []byte, final bool) error
	AuditFacts() remote.AuditFacts
}

// Deps are the chain's outside parts.
type Deps struct {
	Clock  clock.Clock
	Random io.Reader // nil: crypto/rand
	// Remote is the sink in effect now (it is built again when the settings change); nil or a
	// nil answer: no target.
	Remote func() Remote
	// SegmentMax and KeepMax replace the limits of the same names (tests; 0: the limit).
	SegmentMax, KeepMax int64
}

// Entry is one record's own part; seq, ts, boot, prev and hash are the chain's.
type Entry struct {
	Actor     string
	ActorKind string // person, agent or box
	Action    string
	Values    map[string]any
}

// Log is the open chain. Its methods are safe for concurrent use.
type Log struct {
	d     Deps
	mu    sync.Mutex
	root  *os.Root
	chain string
	// chainID mirrors chain for Chain (atomic.Value of string).
	chainID atomic.Value
	seq     int64
	prev    string
	seg     int   // the segment written now (0: none yet)
	size    int64 // its size
}

// Open opens or makes the chain in dir. A missing chain file (a fresh install) or a stored
// chain that cannot be read starts a new chain with a new id.
func Open(dir string, d Deps) (*Log, error) {
	if d.Clock == nil {
		return nil, errors.New("auditlog: a clock is needed")
	}
	if d.SegmentMax <= 0 {
		d.SegmentMax = SegmentMax
	}
	if d.KeepMax <= 0 {
		d.KeepMax = KeepMax
	}
	if err := ensureFolder(dir); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("auditlog: open folder: %w", err)
	}
	l := &Log{d: d, root: root, prev: wire.ZeroHash}
	if err := l.resume(); err != nil {
		if err := l.newChain(); err != nil {
			_ = root.Close()
			return nil, err
		}
	}
	return l, nil
}

// ErrFolder is a chain folder that is missing and cannot be made, or is not a private folder.
var ErrFolder = errors.New("auditlog: the folder is missing or not a private folder")

// ensureFolder checks that dir is a private folder, and makes it only when it is missing. The
// shipped unit makes it (StateDirectory= nmbd/audit) because nmbd's seccomp filter has no
// mkdirat: asking for an existing folder would be refused before the kernel saw it exists.
func ensureFolder(dir string) error {
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(dir, dirMode); err != nil { // 0700 under any umask: private
			return errors.Join(ErrFolder, err)
		}
		return nil
	}
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return errors.Join(ErrFolder, err)
	}
	return nil
}

// Close closes the folder.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.root == nil {
		return nil
	}
	err := l.root.Close()
	l.root = nil
	return err
}

// Chain is the id of the chain written now (remote.CollectorLink.Chain). It takes no lock: the
// sink calls it inside Append, which holds mu.
func (l *Log) Chain() string {
	if id, ok := l.chainID.Load().(string); ok {
		return id
	}
	return ""
}

// LastSeq is the seq of the last record written (0: none in this chain).
func (l *Log) LastSeq() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq
}

// Written is what Append did: the record's seq, and the sink's refusal (nil: queued); the
// record is in the local chain either way.
type Written struct {
	Seq  int64
	Sent error
}

// Append writes one record to the local chain and hands it to the remote sink. final marks the
// closing record of a mode (remote.Sink.AuditEnqueue).
func (l *Log) Append(e Entry, final bool) (Written, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.root == nil {
		return Written{}, ErrClosed
	}
	if l.seg == 0 || l.size >= l.d.SegmentMax {
		if err := l.rotate(); err != nil {
			return Written{}, err
		}
	}
	return l.appendLocked(e, final)
}

// appendLocked seals and writes one record into the segment written now. The caller holds mu.
func (l *Log) appendLocked(e Entry, final bool) (Written, error) {
	line, err := l.seal(e)
	if err != nil {
		return Written{}, err
	}
	if err := l.writeLine(segName(l.seg), line); err != nil {
		return Written{}, err
	}
	l.seq++
	l.prev = hashOf(line)
	l.size += int64(len(line)) + 1
	w := Written{Seq: l.seq, Sent: remote.ErrAuditNoTarget}
	if r := l.remote(); r != nil {
		w.Sent = r.AuditEnqueue(l.seq, line, final)
	}
	return w, nil
}

func (l *Log) remote() Remote {
	if l.d.Remote == nil {
		return nil
	}
	return l.d.Remote()
}

// record is the line of F-04c 3.8.1, members in its order.
type record struct {
	Seq       int64          `json:"seq"`
	TS        int64          `json:"ts"`
	Boot      string         `json:"boot"`
	Actor     string         `json:"actor"`
	ActorKind string         `json:"actor_kind"`
	Action    string         `json:"action"`
	Values    map[string]any `json:"values"`
	Prev      string         `json:"prev"`
	Hash      string         `json:"hash"`
}

// seal makes the next record's line with its hash filled (wire.SealAudit).
func (l *Log) seal(e Entry) ([]byte, error) {
	if !entryValid(e) {
		return nil, ErrEntry
	}
	bs, _ := l.d.Clock.Boot()
	vals := e.Values
	if vals == nil {
		vals = map[string]any{}
	}
	r := record{Seq: l.seq + 1, TS: l.d.Clock.Wall().UnixMilli(), Boot: bs.Boot, Actor: e.Actor,
		ActorKind: e.ActorKind, Action: e.Action, Values: vals, Prev: l.prev}
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, errors.Join(ErrEntry, err)
	}
	line, ok := wire.SealAudit(raw)
	if !ok || len(line) > LineMax {
		return nil, ErrEntry
	}
	return line, nil
}

// Actor kinds of F-04c 3.8.1.
const (
	KindPerson = "person"
	KindAgent  = "agent"
	KindBox    = "box"
)

func entryValid(e Entry) bool {
	kind := e.ActorKind == KindPerson || e.ActorKind == KindAgent || e.ActorKind == KindBox
	return kind && printable(e.Actor, 64) && printable(e.Action, 32)
}

// printable: 1..n printable ASCII characters other than '"' and '\'.
func printable(s string, n int) bool {
	if s == "" || len(s) > n {
		return false
	}
	for i := range len(s) {
		if c := s[i]; c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

func segName(n int) string { return strconv.Itoa(n) + segSuffix }
