package config

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"nmb/internal/config/ini"
	"nmb/internal/statefile"
)

// Revert and the timed confirm (F-04a 3.10.5; C01-R11, O-F04-175; brief 5.3). One pending timed
// change at a time, recorded in STATE/config/pending.json with only stored-safe values: the
// version to go back to, the keys, the change id, the boot stamp, the wall start and the
// deadline in seconds. The expiry itself is a Clock.AfterFunc on the monotonic clock of this
// run; a start that finds the record reverts at once (reason startup).

// PendingName is the pending record's file name in the STATE/config folder.
const PendingName = "pending.json"

const (
	pendingFormat   = 1
	pendingMaxBytes = 64 << 10
	changeIDBytes   = 16
	// MaxConfirmWait bounds the deadline of a timed change.
	MaxConfirmWait = time.Hour
)

// Errors of Revert and Confirm (names only, never a value).
var (
	ErrUnknownVersion = errors.New("config: not a kept version")
	ErrUnknownChange  = errors.New("config: no pending change with this id")
	ErrNoPending      = errors.New("config: timed changes need the pending folder")
)

// pendingRecord is pending.json (brief 5.3, B8).
type pendingRecord struct {
	Format    int      `json:"format"`
	Version   string   `json:"version"`
	Keys      []string `json:"keys"`
	ChangeID  string   `json:"change_id"`
	Boot      string   `json:"boot"`
	StartedTS int64    `json:"started_ts"`
	DeadlineS int64    `json:"deadline_s"`
}

// Pending is what the store tells about the pending timed change.
type Pending struct {
	ChangeID string
	Keys     []string
	Deadline time.Duration
}

func (s *Store) pendingRule() statefile.FileRule {
	return statefile.FileRule{UID: s.opts.UID, GID: statefile.AnyGroup, Mode: versionMode, MaxBytes: pendingMaxBytes,
		AbsentNormal: true}
}

// Pending returns the pending timed change, if any.
func (s *Store) Pending() (Pending, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pend == nil {
		return Pending{}, false
	}
	return Pending{ChangeID: s.pend.ChangeID, Keys: slices.Clone(s.pend.Keys),
		Deadline: time.Duration(s.pend.DeadlineS) * time.Second}, true
}

// UpdateTimed saves the change set like Update and records it as pending: unless Confirm comes
// within wait, the store writes back the pending keys from the version it kept (F-04a 3.10.5).
// A second timed change while one is pending is refused with confirm_pending.
func (w *Writer) UpdateTimed(ctx context.Context, changes []Change, wait time.Duration) (Result, error) {
	s := w.s
	if s.pendDir == nil {
		return Result{}, ErrNoPending
	}
	if !w.bound(changes) {
		return Result{}, ErrChannel
	}
	if wait <= 0 || wait > MaxConfirmWait {
		return Result{}, s.refusal(codeInvalid, "")
	}
	edits, issues := w.validate(changes)
	if len(issues) > 0 {
		s.emit("config_invalid", w.channel, nil)
		return Result{}, &ValidationError{Issues: issues}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pend != nil {
		return Result{}, &ValidationError{Issues: []Issue{{Code: codeConfirmPending,
			Severity: severity(s.opts.Table, codeConfirmPending),
			Details:  map[string]any{"change_id": s.pend.ChangeID, "deadline_s": s.pend.DeadlineS}}}}
	}
	res, err := s.writeLocked(ctx, w.channel, reasonSave, s.editPlan(w.channel, edits))
	if err != nil || res.Version == "" {
		return res, err // nothing to go back to: the change stands untimed
	}
	rec, err := s.newPending(res, wait)
	if err != nil {
		return res, err
	}
	res.ChangeID = rec.ChangeID
	return res, nil
}

// newPending writes pending.json and starts the deadline. The caller holds s.mu.
func (s *Store) newPending(res Result, wait time.Duration) (*pendingRecord, error) {
	var id [changeIDBytes]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	rec := &pendingRecord{Format: pendingFormat, Version: res.Version, Keys: slices.Clone(res.Changed),
		ChangeID: hex.EncodeToString(id[:]), StartedTS: s.opts.Clock.Wall().Unix(), DeadlineS: int64(wait / time.Second)}
	if b, ok := s.opts.Clock.Boot(); ok {
		rec.Boot = b.Boot
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	if err := s.pendDir.WriteAtomic(PendingName, data, s.pendingRule()); err != nil {
		return nil, s.refusal(codeSaveFail, "")
	}
	s.pend = rec
	s.stopTimer = s.opts.Clock.AfterFunc(wait, func() { s.expire(rec.ChangeID, "deadline") })
	return rec, nil
}

// Confirm confirms the pending timed change id: the record is removed and the change stays.
func (s *Store) Confirm(changeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.modeRefusal(); err != nil {
		return err
	}
	if s.pend == nil || s.pend.ChangeID != changeID {
		return ErrUnknownChange
	}
	s.clearPending()
	s.emit("config_confirmed", "", nil)
	return nil
}

// clearPending stops the timer and removes the record. The caller holds s.mu.
func (s *Store) clearPending() {
	if s.stopTimer != nil {
		s.stopTimer()
		s.stopTimer = nil
	}
	s.pend = nil
	if s.pendDir != nil {
		_ = s.pendDir.Remove(PendingName)
	}
}

// expire writes back the pending keys of change id from its kept version (C01-R11): keys saved
// after it stay. why is "deadline" or "startup".
func (s *Store) expire(changeID, why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pend == nil || s.pend.ChangeID != changeID {
		return // confirmed meanwhile
	}
	rec := *s.pend
	edits, err := s.versionEdits(rec.Version, rec.Keys)
	if err == nil {
		// the kept lines go back as file text: a value a stricter type now refuses is a status
		// warning at the next load, never a failed revert (O-F04-181)
		_, err = s.writeLocked(context.Background(), channelRevert, reasonRevert, linePlan(edits))
	}
	if err != nil {
		s.emit("config_revert_failed", why, rec.Keys)
		return // the record stays: the next start tries again
	}
	s.clearPending()
	s.emit("config_reverted", why, rec.Keys)
}

// versionEdits are the edits that give keys their values of the kept version name (a key
// missing there is removed).
func (s *Store) versionEdits(name string, keys []string) ([]ini.Edit, error) {
	text, err := s.readVersion(name)
	if err != nil {
		return nil, err
	}
	doc := ini.Parse(text)
	edits := make([]ini.Edit, 0, len(keys))
	for _, k := range keys {
		sec, key, _ := strings.Cut(k, ".")
		o, ok := doc.Get(sec, key)
		edits = append(edits, ini.Edit{Section: sec, Key: key, Value: o.Value, Remove: !ok})
	}
	return edits, nil
}

// readVersion reads a kept version; name must be one Versions lists.
func (s *Store) readVersion(name string) ([]byte, error) {
	vs, err := s.listVersions()
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(vs, func(v version) bool { return v.name == name }) {
		return nil, ErrUnknownVersion
	}
	return s.versions.Read(name, s.versionRule())
}

// Revert writes the kept version name back as a whole through the normal save (channel and
// reason revert: no writer check and no cross-key refusal, F-04a 3.10.5). A pending timed
// change ends with it.
func (s *Store) Revert(ctx context.Context, name string) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text, err := s.readVersion(name)
	if err != nil {
		return Result{}, err
	}
	res, err := s.writeLocked(ctx, channelRevert, reasonRevert, func(cur reading) ([]byte, []string, bool, error) {
		return text, diffNames(cur.text, text), false, nil
	})
	if err == nil && s.pend != nil {
		s.clearPending()
	}
	return res, err
}

// diffNames are the "section.key" names whose value differs between two texts.
func diffNames(a, b []byte) []string {
	da, db := ini.Parse(a), ini.Parse(b)
	var out []string
	for name := range keyNames(da, db) {
		sec, key, _ := strings.Cut(name, ".")
		x, okA := da.Get(sec, key)
		y, okB := db.Get(sec, key)
		if okA != okB || x.Value != y.Value {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// keyNames are the "section.key" names of the documents.
func keyNames(docs ...*ini.Doc) map[string]bool {
	names := map[string]bool{}
	for _, d := range docs {
		for _, sec := range d.Sections() {
			for _, o := range d.Options(sec) {
				names[sec+"."+o.Key] = true
			}
		}
	}
	return names
}

// startPending runs at nmbd's start-up step (Options.Startup, C01-R07): a record left by an
// earlier run counts as "not confirmed" and is reverted now (reason startup); a broken record
// cannot name what to write back and is removed with an event.
func (s *Store) startPending() {
	data, err := s.pendDir.Read(PendingName, s.pendingRule())
	if statefile.ReasonOf(err) == statefile.ReasonMissing {
		return
	}
	var rec pendingRecord
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(&rec) != nil || rec.Format != pendingFormat || rec.ChangeID == "" || len(rec.Keys) == 0 {
		_ = s.pendDir.Remove(PendingName)
		s.emit("config_revert_failed", "pending_broken", nil)
		return
	}
	s.mu.Lock()
	s.pend = &rec
	s.mu.Unlock()
	s.expire(rec.ChangeID, "startup")
}
