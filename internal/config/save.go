package config

import (
	"context"
	"errors"
	"slices"
	"strings"
	"syscall"
	"time"

	"nmb/internal/config/ini"
	"nmb/internal/config/migrate"
	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// Op is the operation of one change (F-04a 3.10.1).
type Op string

// The operations: Set a value; Clear and Remove take the line out, so the key has its default
// again (a secret is then unset).
const (
	OpSet    Op = "set"
	OpClear  Op = "clear"
	OpRemove Op = "remove"
)

// KeepMark keeps the current value on every input path and is never stored (F-04a 3.6).
const KeepMark = "__KEEP_CURRENT__"

// Save limits (F-04a 3.10.4; C01-R05).
const (
	LockWait             = 10 * time.Second
	reasonSave           = "save"
	codeSecret           = "secret_empty_use_clear"
	codeWriter           = "writer_not_allowed"
	codeUnknown          = "unknown_key"
	codeSaveFail         = "save_failed"
	codeTooLarge         = "file_too_large"
	codeNoFile           = "file_unreadable"
	codeInvalid          = "invalid"
	codeConfirmPending   = "confirm_pending"
	codeKeepMark         = "keep_mark"
	codeGeneratedMissing = "generated_missing"
	channelRevert        = "revert"
	reasonRevert         = "revert"
	modeKey              = "user_agent_mode" // of [speedtest] (migrate.KeyUserAgentMode)
)

// Change is one key change of a change set.
type Change struct {
	Key   string
	Op    Op
	Value string
}

// Result is the answer of a saved change set.
type Result struct {
	Changed    []string // the keys whose lines changed
	Normalised bool     // the file was rewritten in the form Python reads
	Snapshot   SnapshotID
	Version    string // the kept previous file ("" when there was none)
	ChangeID   string // the pending timed change (UpdateTimed only)
	Apply      []ApplyOutcome
	Warnings   []Issue // rules of effect warn the saved values break (saved with a status entry)
}

// ValidationError refuses a change set: nothing was written. Its text holds codes and key
// names only.
type ValidationError struct{ Issues []Issue }

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Issues))
	for _, is := range e.Issues {
		parts = append(parts, is.Key+": "+is.Code)
	}
	return "config: change refused: " + strings.Join(parts, ", ")
}

// Writer is the adapter of one channel (C01-R10): the channel is the adapter's, never a field
// a caller fills. The wiring hands each adapter to its one caller.
type Writer struct {
	s       *Store
	channel string
	gate    func(Change) bool // nil: every change of the channel's writers; else only those it passes
}

// updateChannels are the channels whose callers change keys through Update (O-F04-176); every
// other channel has its own operation (imports, Reset, Revert) or none (collector).
var updateChannels = []string{"api", "cli", "bot", "system", "migration"}

// ErrChannel refuses an adapter whose channel may not call Update (C01-R10).
var ErrChannel = errors.New("config: this channel cannot change keys through Update")

// Writer returns the adapter of channel.
func (s *Store) Writer(channel string) *Writer { return &Writer{s: s, channel: channel} }

// FirstStartWriter is S-01's setup.set adapter (O-F04-176, D22): channel firststart, only for
// [uplink_trust] networks and only while open (P-03's first-start state) says so.
func (s *Store) FirstStartWriter(open func() bool) *Writer {
	return &Writer{s: s, channel: ChannelFirstStart, gate: func(c Change) bool {
		return c.Key == keyTrustNetworks && open()
	}}
}

// keyTrustNetworks is the one key S-01's first-start adapter may set.
const keyTrustNetworks = "uplink_trust.networks"

// bound reports whether the adapter may pass changes to Update.
func (w *Writer) bound(changes []Change) bool {
	if w.gate == nil {
		return slices.Contains(updateChannels, w.channel)
	}
	for _, c := range changes {
		if !w.gate(c) {
			return false
		}
	}
	return true
}

// Update validates the change set, then under the lock re-reads the file, applies the set, keeps
// the previous file as a version, writes through an own temporary file and publishes (F-04a
// 3.10.1-3.10.5). Any error writes nothing.
func (w *Writer) Update(ctx context.Context, changes []Change) (Result, error) {
	if !w.bound(changes) {
		return Result{}, ErrChannel
	}
	edits, issues := w.validate(changes)
	if len(issues) > 0 {
		w.s.emit("config_invalid", w.channel, nil)
		return Result{}, &ValidationError{Issues: issues}
	}
	if len(edits) == 0 {
		return Result{Snapshot: w.s.Snapshot().ID()}, nil
	}
	return w.s.save(ctx, w.channel, edits)
}

// validate checks each change without the lock: the mark, a known active key, the writer of
// the channel, the empty secret and the type (F-04a 3.10.1).
func (w *Writer) validate(changes []Change) ([]ini.Edit, []Issue) {
	tab := w.s.opts.Table
	var edits []ini.Edit
	var issues []Issue
	bad := func(key, code string) {
		issues = append(issues, Issue{Key: key, Code: code, Severity: severity(tab, code)})
	}
	for _, c := range changes {
		if c.Op == OpSet && c.Value == KeepMark {
			continue // a no-op, never stored (O-F04-173)
		}
		k, ok := tab.Lookup(c.Key)
		switch {
		case !ok || k.Status != schema.StatusActive:
			bad(c.Key, codeUnknown)
			continue
		case !k.MayWrite(w.channel):
			bad(c.Key, codeWriter)
			continue
		}
		e, code := editOf(k, c)
		if code != "" {
			bad(c.Key, code)
			continue
		}
		if k.Name == migrate.KeyUserAgent {
			edits = append(edits, w.s.agentLines(k, c, e)...) // 3.9: native form, or the bridge form
			continue
		}
		edits = append(edits, e)
	}
	return edits, issues
}

// editOf turns one change of a known key into a line edit, or a refusal code.
func editOf(k schema.Key, c Change) (ini.Edit, string) {
	e := ini.Edit{Section: k.Section, Key: k.Key}
	switch c.Op {
	case OpClear, OpRemove:
		e.Remove = true
		return e, ""
	case OpSet:
	default:
		return e, codeInvalid
	}
	if c.Value == "" && k.Class == schema.ClassSecret {
		return e, codeSecret
	}
	if strings.TrimSpace(c.Value) != c.Value {
		return e, "whitespace"
	}
	r := value.Check(k, c.Value)
	if !r.OK || len(r.Problems) > 0 {
		if len(r.Problems) > 0 {
			return e, r.Problems[0].Code
		}
		return e, codeInvalid
	}
	e.Value = r.Text
	return e, ""
}

// emit reports one event when the wiring gave a sink.
func (s *Store) emit(kind, channel string, keys []string) {
	if s.opts.Events != nil {
		s.opts.Events(Event{Kind: kind, Channel: channel, Keys: keys, Severity: eventSeverity[kind]})
	}
}

// Event kinds and their severities (F-04c 3.4.5; F-04a 3.10.5: an access key is a warn).
const kindSecurity = "config_security_change"

var eventSeverity = map[string]string{
	"config_saved":              "info",
	"config_invalid":            "warn",
	kindSecurity:                "warn",
	"config_confirmed":          "info",
	"config_reverted":           "warn",
	"config_revert_failed":      "error",
	"config_restore_begun":      "info",
	"config_import_refused":     "warn",
	"config_apply_failed":       "error",
	"config_reloaded":           "info",
	"config_unreadable":         "error",
	kindConflict:                "crit",
	"box_uid_created":           "info",
	"box_uid_unreadable":        "warn",
	"box_uid_replaced":          "warn",
	"config_migrated":           "info",
	"config_trust_fold_refused": "warn",
	"config_trust_fold_full":    "warn",
	"config_boot_copy_failed":   "warn",
	"config_boot_copy_edited":   "warn",
}

// refusal is a save refused after validation.
func (s *Store) refusal(code, key string) error {
	return &ValidationError{Issues: []Issue{{Key: key, Code: code, Severity: severity(s.opts.Table, code)}}}
}

// plan turns the file as read under the lock into the text to write: the keys it changes and
// whether the file was normalised. An error writes nothing.
type plan func(cur reading) (text []byte, changed []string, normalised bool, err error)

// save runs the locked part of an update.
func (s *Store) save(ctx context.Context, channel string, edits []ini.Edit) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeLocked(ctx, channel, reasonSave, s.editPlan(channel, edits))
}

// editPlan applies line edits; the cross-key rules refuse it, except for the channel revert
// (F-04a 3.9.2: a revert brings back what was there); a key of the pending timed change is
// refused with confirm_pending for every other channel (C01-R11).
func (s *Store) editPlan(channel string, edits []ini.Edit) plan {
	return func(cur reading) ([]byte, []string, bool, error) {
		changed := changedNames(edits)
		if err := s.pendingRefusal(channel, changed); err != nil {
			return nil, nil, false, err
		}
		edits := s.withAliases(cur.text, edits)
		text, normalised := s.applyEdits(cur.text, edits)
		if channel != channelRevert {
			if issues := ruleIssues(s.opts.Table, load(s.opts.Table, text, OriginNative).values, changed); len(issues) > 0 {
				s.emit("config_invalid", channel, nil)
				return nil, nil, false, &ValidationError{Issues: issues}
			}
		}
		if key := s.readBack(text, edits); key != "" {
			return nil, nil, false, s.refusal(codeSaveFail, key)
		}
		return text, changed, normalised, nil
	}
}

// pendingRefusal refuses a change of a key of the pending timed change (C01-R11). The caller
// holds s.mu.
func (s *Store) pendingRefusal(channel string, changed []string) error {
	if channel == channelRevert || s.pend == nil {
		return nil
	}
	if i := slices.IndexFunc(changed, func(n string) bool { return slices.Contains(s.pend.Keys, n) }); i >= 0 {
		return s.refusal(codeConfirmPending, changed[i])
	}
	return nil
}

// writeLocked takes the file lock, re-reads the file, runs p, keeps the previous file as a
// version with reason, writes and publishes. The caller holds s.mu.
func (s *Store) writeLocked(ctx context.Context, channel, reason string, p plan) (Result, error) {
	return s.writeOver(ctx, channel, reason, p, false)
}

// writeOver is writeLocked; over lets Reset and a whole restore replace an unreadable file
// (F-04a 3.4.2, O-F04-008).
func (s *Store) writeOver(ctx context.Context, channel, reason string, p plan, over bool) (Result, error) {
	if err := s.modeRefusal(); err != nil {
		return Result{}, err
	}
	if !s.groupMember() { // before anything is created (O-F04-250)
		return Result{}, &ValidationError{Issues: []Issue{{Code: codeSaveFail, Severity: severity(s.opts.Table, codeSaveFail),
			Details: map[string]any{"reason": "group"}}}}
	}
	lock, err := s.takeLock(ctx)
	if err != nil {
		return Result{}, &ValidationError{Issues: []Issue{{Code: codeSaveFail, Severity: severity(s.opts.Table, codeSaveFail),
			Details: map[string]any{"reason": "busy"}}}} // the lock stayed taken for LockWait
	}
	defer lock.release()
	cur := s.read()
	if cur.state == StateUnreadable && !over {
		return Result{}, s.refusal(codeNoFile, "")
	}
	text, changed, normalised, err := p(cur)
	if err != nil {
		return Result{}, err
	}
	if len(text) > MaxFileBytes {
		return Result{}, s.refusal(codeTooLarge, "")
	}
	res := Result{Normalised: normalised, Changed: changed}
	if cur.state == StateUnreadable {
		res.Version = s.keepUnreadable() // B19: the file the store could not read is kept aside
	}
	if cur.state == StateOK {
		if res.Version, err = s.keepVersion(cur.text, reason); err != nil {
			return Result{}, s.refusal(codeSaveFail, "")
		}
	}
	if err := s.conf.WriteAtomic(FileName, text, s.fileRule()); err != nil {
		return Result{}, s.refusal(codeSaveFail, "")
	}
	s.noteWritten()
	s.requestSync(text)
	res.Snapshot = s.publish(reading{text: text, state: StateOK}).ID()
	res.Warnings = warnIssues(s.opts.Table, load(s.opts.Table, text, OriginNative).values, changed)
	s.emit("config_saved", channel, res.Changed)
	s.emitSecurity(channel, res.Changed)
	s.notify(res.Snapshot, res.Changed, channel)
	res.Apply = s.applyRestarts(res.Changed)
	return res, nil
}

// changedNames are the "section.key" names of the edits.
func changedNames(edits []ini.Edit) []string {
	out := make([]string, 0, len(edits))
	for _, e := range edits {
		out = append(out, e.Section+"."+e.Key)
	}
	return out
}

// emitSecurity reports one config_security_change per access key changed (F-04a 3.9.2,
// F04a-R20, O-F04-127): the key and the channel, never the value.
func (s *Store) emitSecurity(channel string, changed []string) {
	for _, name := range changed {
		if k, ok := s.opts.Table.Lookup(name); ok && k.AccessKey {
			s.emit(kindSecurity, channel, []string{name})
		}
	}
}

// readBack parses what would be written: every set key must read back as set and every removed
// key must be gone from the file; it returns the first key that does not ("" when all do).
func (s *Store) readBack(text []byte, edits []ini.Edit) string {
	l := load(s.opts.Table, text, OriginNative)
	for _, e := range edits {
		name := e.Section + "." + e.Key
		o, inFile := l.doc.Get(e.Section, e.Key)
		got, ok := l.values[name]
		if k, known := s.opts.Table.Lookup(name); !known || k.Status != schema.StatusActive || name == migrate.KeyUserAgent {
			got, ok = o.Value, inFile // a line the value table does not hold (the bridge's mode line)
		}
		switch {
		case e.Remove && inFile:
			return name
		case !e.Remove && (!ok || got != e.Value):
			return name
		}
	}
	return ""
}

// takeLock takes nmb.conf's lock within LockWait (C01-R05), fairly: a saver first queues on
// the turnstile nmb.conf.queue, then waits for nmb.conf.lock blocking in the kernel, and lets
// the turnstile go once it holds the lock. A writer that releases the lock and wants it again
// must pass the turnstile, which the waiter holds, so it cannot take the lock back first
// (quality review: a polling waiter was starved). The wait ends early when ctx ends.
func (s *Store) takeLock(ctx context.Context) (*lockFile, error) {
	ctx, cancel := s.opts.Clock.WithTimeout(ctx, LockWait)
	defer cancel()
	turn, err := s.confDir.openLock(QueueName, lockMode, s.opts.UID, []uint32{s.opts.UID})
	if err != nil {
		return nil, err
	}
	if err := waitLock(ctx, turn); err != nil {
		return nil, err
	}
	defer turn.release()
	lock, err := s.confDir.openLock(LockName, lockMode, s.opts.UID, s.opts.LockOwners)
	if err != nil {
		return nil, err
	}
	if err := waitLock(ctx, lock); err != nil {
		return nil, err
	}
	return lock, nil
}

// waitLock takes l's flock, waiting in the kernel until ctx ends. On failure l is released (an
// abandoned wait lets the lock go the moment it would have been granted).
func waitLock(ctx context.Context, l *lockFile) error {
	if err := l.tryLock(); !errors.Is(err, errLockBusy) {
		if err != nil {
			l.release()
		}
		return err
	}
	got := make(chan error, 1)
	go func() { got <- l.lockWait() }()
	select {
	case err := <-got:
		if err != nil {
			l.release()
		}
		return err
	case <-ctx.Done():
		go func() {
			<-got
			l.release()
		}()
		return ctx.Err()
	}
}

// agentLines are the edits of a native set or clear of user_agent (brief 3.9): without a Python
// reader of the lines the mode line goes; with one the bridge form is written (custom and the
// value, or nmb_identity and the own identity text for Python).
func (s *Store) agentLines(k schema.Key, c Change, e ini.Edit) []ini.Edit {
	if !s.Mode().PythonReader {
		return []ini.Edit{e, {Section: k.Section, Key: modeKey, Remove: true}}
	}
	custom := ""
	if c.Op == OpSet {
		custom = e.Value
	}
	lines := migrate.LinesForSet(custom, false, true, "NetworkMeasureBox/"+s.opts.Version+" (python)")
	return []ini.Edit{{Section: k.Section, Key: modeKey, Value: lines.Mode}, {Section: k.Section, Key: k.Key, Value: lines.Value}}
}

// withAliases adds the alias lines a save of a canonical key writes beside it (3.11.2): every
// alias while a Python reader of the keys remains, else only an alias the file already has.
func (s *Store) withAliases(text []byte, edits []ini.Edit) []ini.Edit {
	raw := rawValues(ini.Parse(text))
	out := slices.Clone(edits)
	for _, e := range edits {
		for _, alias := range migrate.AliasesToWrite(s.opts.Table, raw, e.Section+"."+e.Key, s.Mode().PythonReader) {
			sec, key, _ := strings.Cut(alias, ".")
			out = append(out, ini.Edit{Section: sec, Key: key, Value: e.Value, Remove: e.Remove})
		}
	}
	return out
}

// groupMember reports whether the CONFIG folder's group is one of the store's groups (the files
// it writes take the folder's group).
func (s *Store) groupMember() bool {
	var st syscall.Stat_t
	if syscall.Fstat(s.confDir.fd, &st) != nil {
		return false
	}
	groups, err := s.groups()
	if err != nil {
		return false
	}
	return slices.Contains(groups, int(st.Gid))
}
