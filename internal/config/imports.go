package config

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	nmbclock "nmb/internal/clock"
	"slices"
	"strings"
	"time"

	"nmb/internal/config/ini"
	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// Imports (F-04a 3.8; brief 3.3; O-F04-167, -168, -176, -191, B16, B19): one partial import for
// the boot copy, the USB stick, a merge restore and first start; a whole restore only with a
// single-use restore id; Reset. The channel of each comes from its caller's binding, never from
// the text.

// Modes of config.import and the channels.
const (
	ModePartial = "partial"
	ModeWhole   = "whole"
	ModeReset   = "reset"

	ChannelBootCopy   = "bootcopy"
	ChannelUSB        = "usb"
	ChannelRestore    = "restore"
	ChannelFirstStart = "firststart"
	ChannelReset      = "reset"

	// MaxPartialBytes is the limit of a partial import (O-F04-128); a whole one has MaxFileBytes.
	MaxPartialBytes = 256 << 10
	// RestoreIDLife is how long a restore id is valid (B16).
	RestoreIDLife = 10 * time.Minute
	// MaxRestoreIDs bounds the ids held at once; a new one drops the oldest.
	MaxRestoreIDs = 8

	sectionUSBImport = "usb_import"
	defaultGenerated = "generated"
)

// Errors of the import entry (names only).
var (
	ErrInvalidPair = errors.New("config: mode and channel do not pair")
	ErrRestoreID   = errors.New("config: no valid restore id")
	errNoChange    = errors.New("config: nothing to change")
)

// importReason is the version reason of each import channel (F-04a 3.10.5, O-F04-180).
var importReason = map[string]string{
	ChannelBootCopy: "import-boot", ChannelUSB: "import-usb", ChannelRestore: "restore", ChannelFirstStart: "firststart",
}

// ImportResult is the answer of an import: the saved result, the keys kept (an empty secret
// over a set one) and every refused key with its code (names and codes only).
type ImportResult struct {
	Result
	Kept    []string
	Refused []Issue
}

// Import is the config.import handler (O-F04-176): partial with bootcopy, usb, restore or
// firststart; whole with restore and a restore id; reset with reset; every other pair invalid.
func (s *Store) Import(ctx context.Context, mode, channel string, text []byte, restoreID string) (ImportResult, error) {
	switch {
	case mode == ModePartial && importReason[channel] != "":
		return s.ImportPartial(ctx, text, channel)
	case mode == ModeWhole && channel == ChannelRestore:
		res, err := s.ImportWhole(ctx, text, restoreID)
		return ImportResult{Result: res}, err
	case mode == ModeReset && channel == ChannelReset:
		res, err := s.Reset(ctx, text)
		return ImportResult{Result: res}, err
	}
	return ImportResult{}, ErrInvalidPair
}

// ImportPartial applies the key lines of text that pass, in the order of O-F04-167; keys the
// text does not name stay unchanged; a refused key is reported, the others are applied.
func (s *Store) ImportPartial(ctx context.Context, text []byte, channel string) (ImportResult, error) {
	if importReason[channel] == "" {
		return ImportResult{}, ErrInvalidPair
	}
	if len(text) > MaxPartialBytes {
		return ImportResult{}, s.refusal(codeTooLarge, "")
	}
	var out ImportResult
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.writeLocked(ctx, channel, importReason[channel], s.partialPlan(text, channel, &out))
	if errors.Is(err, errNoChange) {
		return out, nil
	}
	out.Result = res
	return out, err
}

// partialPlan checks each key line against the file read under the lock.
func (s *Store) partialPlan(text []byte, channel string, out *ImportResult) plan {
	return func(cur reading) ([]byte, []string, bool, error) {
		curVals := defaults(s.opts.Table, false)
		if cur.state == StateOK {
			curVals = load(s.opts.Table, cur.text, s.opts.Origin).values
		}
		edits := map[string]ini.Edit{}
		for _, o := range lastOptions(ini.Parse(text)) {
			s.importLine(o, channel, curVals, edits, out)
		}
		for s.refuseByRules(cur, edits, out) {
		}
		if len(edits) == 0 {
			return nil, nil, false, errNoChange
		}
		list := editList(edits)
		newText, normalised := s.applyEdits(cur.text, list)
		if key := s.readBack(newText, list); key != "" {
			return nil, nil, false, s.refusal(codeSaveFail, key)
		}
		return newText, changedNames(list), normalised, nil
	}
}

// lastOptions are the options of a document in line order (the last value of a key counts).
func lastOptions(d *ini.Doc) []ini.Option {
	var opts []ini.Option
	for _, sec := range d.Sections() {
		opts = append(opts, d.Options(sec)...)
	}
	slices.SortFunc(opts, func(a, b ini.Option) int { return a.Line - b.Line })
	return opts
}

// importLine checks one key line: mark, unchanged, unknown, writer, empty secret, type.
func (s *Store) importLine(o ini.Option, channel string, cur Values, edits map[string]ini.Edit, out *ImportResult) {
	name := o.Section + "." + o.Key
	k, known := s.opts.Table.Lookup(name)
	known = known && k.Status == schema.StatusActive
	if o.Section == sectionUSBImport || o.Value == KeepMark || (known && unchanged(k, o.Value, cur[name])) {
		return // nothing reported
	}
	code := s.importRefusal(o.Section, k, known, channel, cur)
	if code == "" && o.Value == "" {
		if k.Class == schema.ClassSecret && cur[name] != "" {
			out.Kept = append(out.Kept, name)
			return
		}
		edits[name] = ini.Edit{Section: k.Section, Key: k.Key, Remove: true}
		return
	}
	var e ini.Edit
	if code == "" {
		e, code = editOf(k, Change{Key: name, Op: OpSet, Value: o.Value})
	}
	if code != "" {
		out.Refused = append(out.Refused, Issue{Key: name, Code: code, Line: o.Line, Severity: severity(s.opts.Table, code)})
		return
	}
	edits[name] = e
}

// unchanged: the value reads as the current one (canonical comparison).
func unchanged(k schema.Key, v, current string) bool {
	r := value.Check(k, v)
	return r.OK && len(r.Problems) == 0 && r.Text == current
}

// importRefusal is the code of an unknown section or key, or of a writer the channel may not be.
func (s *Store) importRefusal(section string, k schema.Key, known bool, channel string, cur Values) string {
	switch _, ok := s.opts.Table.Section(section); {
	case !ok:
		return codeUnknownSection
	case !known: // a reserved section has no keys yet
		return codeUnknown
	case !s.mayImport(k, channel, cur):
		return codeWriter
	}
	return ""
}

// mayImport is the writer check of an import (O-F04-176, O-F04-191): firststart only for a
// generated key that is still missing.
func (s *Store) mayImport(k schema.Key, channel string, cur Values) bool {
	if !k.MayWrite(channel) {
		return false
	}
	return channel != ChannelFirstStart || (k.DefaultRule == defaultGenerated && cur[k.Name] == "")
}

// refuseByRules is one round of O-F04-168: a refusing rule that the merged result breaks refuses
// every key of it that the import changes, also when the current file already broke it (the
// rules/import-multi-key and guest-psk vectors pin this; a rule the file breaks while the import
// changes none of its keys refuses nothing, because no changed key is in it). It reports whether
// it refused anything.
func (s *Store) refuseByRules(cur reading, edits map[string]ini.Edit, out *ImportResult) bool {
	if len(edits) == 0 {
		return false
	}
	text, _ := s.applyEdits(cur.text, editList(edits))
	merged := load(s.opts.Table, text, OriginNative).values
	any := false
	for _, r := range s.opts.Table.Rules() {
		if r.Effect != effectRefuse || broken(r, merged) != vTrue {
			continue
		}
		for _, k := range r.Keys {
			if _, ok := edits[k]; ok {
				delete(edits, k)
				out.Refused = append(out.Refused, Issue{Key: k, Code: r.Code, Severity: severity(s.opts.Table, r.Code)})
				any = true
			}
		}
	}
	return any
}

// editList is the edits in key order.
func editList(edits map[string]ini.Edit) []ini.Edit {
	out := make([]ini.Edit, 0, len(edits))
	for _, e := range edits {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b ini.Edit) int {
		if c := compareStr(a.Section, b.Section); c != 0 {
			return c
		}
		return compareStr(a.Key, b.Key)
	})
	return out
}

func compareStr(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// BeginRestore gives a restore id for one whole restore (B16): single use, RestoreIDLife long,
// in memory only. actor names who started it (for the event; never stored).
func (s *Store) BeginRestore(actor string) (string, error) {
	var b [changeIDBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b[:])
	s.mu.Lock()
	if s.restoreIDs == nil {
		s.restoreIDs = map[string]nmbclock.Mono{}
	}
	now := s.opts.Clock.Mono()
	for old, until := range s.restoreIDs {
		if !now.Before(until) {
			delete(s.restoreIDs, old) // expired ids are dropped, so the map stays small
		}
	}
	for len(s.restoreIDs) >= MaxRestoreIDs {
		s.dropOldestRestoreID()
	}
	s.restoreIDs[id] = now.Add(RestoreIDLife)
	s.mu.Unlock()
	s.emit("config_restore_begun", ChannelRestore, []string{actor})
	return id, nil
}

// dropOldestRestoreID removes the id that expires first. The caller holds s.mu.
func (s *Store) dropOldestRestoreID() {
	first := ""
	for id, until := range s.restoreIDs {
		if first == "" || until.Before(s.restoreIDs[first]) {
			first = id
		}
	}
	delete(s.restoreIDs, first)
}

// ImportWhole replaces the file with text, a restore of the box's own verified backup (F-04a
// 3.8.3): only with a valid restore id, which it uses up; unknown keys of the text are kept; an
// unreadable file may be replaced.
func (s *Store) ImportWhole(ctx context.Context, text []byte, restoreID string) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.restoreIDs[restoreID]
	delete(s.restoreIDs, restoreID)
	if !ok || !s.opts.Clock.Mono().Before(until) {
		return Result{}, ErrRestoreID
	}
	if len(text) > MaxFileBytes {
		return Result{}, s.refusal(codeTooLarge, "")
	}
	return s.writeOver(ctx, ChannelRestore, importReason[ChannelRestore], func(cur reading) ([]byte, []string, bool, error) {
		return text, diffNames(cur.text, text), false, nil
	}, true)
}

// Reset writes text (the defaults and the generated values P-03 sends; empty: every default)
// and then removes every kept version and pending.json, which hold the old secrets (B19). It
// may replace an unreadable file.
func (s *Store) Reset(ctx context.Context, text []byte) (Result, error) {
	if len(text) > MaxFileBytes {
		return Result{}, s.refusal(codeTooLarge, "")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.writeOver(ctx, ChannelReset, ChannelReset, func(cur reading) ([]byte, []string, bool, error) {
		return text, diffNames(cur.text, text), false, nil
	}, true)
	if err != nil {
		return res, err
	}
	s.clearPending()
	vs, err := s.listVersions()
	for _, v := range vs {
		if v.name == res.Version && strings.HasSuffix(v.name, "."+reasonUnreadable) {
			continue // over an unreadable file: exactly the one version unreadable stays (B19)
		}
		if rerr := s.versions.Remove(v.name); rerr != nil && err == nil {
			err = rerr
		}
	}
	if !strings.HasSuffix(res.Version, "."+reasonUnreadable) {
		res.Version = ""
	}
	return res, err
}
