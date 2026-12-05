//go:build !router

package maint

import (
	"bytes"
	"errors"
	"os"
	"slices"
)

// Self-heal (package HEAL slice 3; Python nmb/common/heal.py audit_system_health and
// auto_heal_all, tiers 1-3, /api/heal/*). Every step is one of a fixed set, on a fixed name:
//   - tier 1: a restart of a unit of Units (asked, or automatic after Policy.Failures failures
//     within Policy.Minutes when Policy.On; off by default);
//   - tier 2: a settings file of SettingsFiles that fails its check is put back from the last
//     good copy the helper keeps (it copies each file that passes at every run);
//   - tier 3: nmbd crash-loops (systemd gave up on it) and nmbd.previous exists beside it: the
//     helper puts nmbd.previous back as nmbd, once, and starts nmbd.service again.
// Each step done, refused or failed is a line of the history in the published status.

// Bounds of the automatic tier 1.
const (
	MinFailures     = 2
	MaxFailures     = 10
	MinMinutes      = 5
	MaxMinutes      = 1440
	defaultFailures = 3
	defaultMinutes  = 10
	// maxAutoPerDay bounds the automatic restarts of one unit in 24 hours.
	maxAutoPerDay = 6
	// historyMax is the number of heal lines kept.
	historyMax = 20
	// crashLoopRestarts is the restart count of nmbd over which a failed nmbd is a crash loop.
	crashLoopRestarts = 5
	day               = 24 * 3600
	// settingMax is the largest settings file the helper reads.
	settingMax = 8192
)

// Policy is the automatic tier 1: restart a unit of Units after Failures failures within
// Minutes minutes. Off by default.
type Policy struct {
	On       bool `json:"on"`
	Failures int  `json:"failures"`
	Minutes  int  `json:"minutes"`
}

// DefaultPolicy is the policy before the owner set one.
func DefaultPolicy() Policy { return Policy{Failures: defaultFailures, Minutes: defaultMinutes} }

// Valid reports whether both numbers are within their bounds.
func (p Policy) Valid() bool {
	return p.Failures >= MinFailures && p.Failures <= MaxFailures && p.Minutes >= MinMinutes && p.Minutes <= MaxMinutes
}

// SettingsFiles are the settings files of nmbd's state folder tier 2 looks after.
func SettingsFiles() []string { return []string{"bot-settings.conf", "box-settings.conf"} }

// SettingAllowed reports whether name is in SettingsFiles.
func SettingAllowed(name string) bool { return slices.Contains(SettingsFiles(), name) }

// States of a settings file.
const (
	SetOK      = "ok"
	SetBroken  = "broken"
	SetMissing = "missing"
)

// States of tier 3.
const (
	RollNone       = "none"
	RollDone       = "done"
	RollFailed     = "failed"
	RollNoPrevious = "no_previous"
)

// Reason codes of the heal steps.
const (
	ReasonNotBroken  = "not_broken"
	ReasonNoGood     = "no_good_copy"
	ReasonRestore    = "restore_failed"
	ReasonNoPrevious = "no_previous"
	ReasonRollback   = "rollback_failed"
)

// Setting is one settings file as the audit saw it.
type Setting struct {
	File   string `json:"file"`
	State  string `json:"state"`   // ok, broken, missing
	Good   bool   `json:"good"`    // a good copy is kept
	GoodAt int64  `json:"good_at"` // when it was taken (Unix seconds; 0: none)
}

// Event is one heal step: when, the tier, the action, its target (a unit or file of the fixed
// lists, or "nmbd"), who asked and the result with its reason code.
type Event struct {
	At     int64  `json:"at"`
	Tier   int    `json:"tier"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	By     string `json:"by"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

// Heal is the self-heal part of the published status.
type Heal struct {
	Policy   Policy    `json:"policy"`
	Settings []Setting `json:"settings"`
	Nmbd     string    `json:"nmbd"`     // nmbd.service's ActiveState word
	Rollback string    `json:"rollback"` // tier 3: none, done, failed, no_previous
	History  []Event   `json:"history"`
}

// NmbdState is nmbd.service as systemd sees it.
type NmbdState struct {
	Active    string // ActiveState
	Result    string // Result
	NRestarts int
}

// CrashLoop reports whether systemd gave up on nmbd (failed after its start limit, or after many restarts).
func (n NmbdState) CrashLoop() bool {
	return n.Active == "failed" && (n.Result == "start-limit-hit" || n.NRestarts >= crashLoopRestarts)
}

// ErrNoPrevious is a rollback without nmbd.previous.
var ErrNoPrevious = errors.New("maint: no previous nmbd")

// HealSys is the machine for self-heal (fixed programs, names and folders; a fake in tests).
type HealSys interface {
	// FailedSince is the unit's failure mark (systemd's InactiveEnterTimestampMonotonic) when
	// its ActiveState is failed; ok false otherwise.
	FailedSince(unit string) (mark uint64, ok bool)
	Nmbd() NmbdState
	// Rollback puts nmbd.previous back as nmbd and starts nmbd.service (ErrNoPrevious).
	Rollback() error
	// ReadSetting reads a file of SettingsFiles (os.ErrNotExist when there is none).
	ReadSetting(name string) ([]byte, error)
	// RestoreSetting replaces a file of SettingsFiles, keeping its owner.
	RestoreSetting(name string, b []byte) error
}

// HealState is what the helper keeps between runs.
type HealState struct {
	Policy   Policy               `json:"policy"`
	Fails    map[string][]Failure `json:"fails,omitempty"`
	Autos    map[string][]int64   `json:"autos,omitempty"`
	Rollback string               `json:"rollback,omitempty"`
	History  []Event              `json:"history,omitempty"`
	GoodAt   map[string]int64     `json:"good_at,omitempty"`
}

// Failure is one failure of a unit seen by the helper: its mark and when it was seen.
type Failure struct {
	Mark uint64 `json:"mark"`
	At   int64  `json:"at"`
}

// HealStore keeps the heal state and the good copies of the settings files.
type HealStore interface {
	LoadHeal() HealState
	SaveHeal(HealState) error
	LoadGood(name string) ([]byte, bool)
	SaveGood(name string, b []byte) error
}

// Healer is the self-heal part of the helper. Valid checks a settings file's text.
type Healer struct {
	Sys   HealSys
	Store HealStore
	Valid func(name string, b []byte) bool
}

func (h *Healer) note(s *HealState, e Event) {
	s.History = append(s.History, e)
	if n := len(s.History); n > historyMax {
		s.History = slices.Clone(s.History[n-historyMax:])
	}
}

// Request handles the heal actions of a request (ok false: not a heal action).
func (h *Healer) Request(w Want, now int64) (result, reason string, ok bool) {
	if h == nil {
		return "", "", false
	}
	s := h.Store.LoadHeal()
	by := w.By
	if by == "" {
		by = ByWeb
	}
	switch w.Action {
	case ActSettingsRestore:
		result, reason = h.restore(w.File)
		h.note(&s, Event{At: now, Tier: 2, Action: w.Action, Target: w.File, By: by, Result: result, Reason: reason})
	case ActAutoPolicy:
		s.Policy, result = *w.Auto, "done"
		h.note(&s, Event{At: now, Tier: 1, Action: w.Action, By: by, Result: result})
	case ActRestart:
		return "", "", false // the restart itself is the Applier's; Noted records it
	default:
		return "", "", false
	}
	_ = h.Store.SaveHeal(s)
	return result, reason, true
}

// Noted records a tier-1 restart asked through a request.
func (h *Healer) Noted(w Want, now int64, result, reason string) {
	if h == nil || w.Action != ActRestart {
		return
	}
	by := w.By
	if by == "" {
		by = ByWeb
	}
	s := h.Store.LoadHeal()
	h.note(&s, Event{At: now, Tier: 1, Action: w.Action, Target: w.Unit, By: by, Result: result, Reason: reason})
	_ = h.Store.SaveHeal(s)
}

// restore puts back one settings file from its good copy when it fails its check.
func (h *Healer) restore(name string) (string, string) {
	if !SettingAllowed(name) {
		return "refused", ReasonBadRequest
	}
	b, err := h.Sys.ReadSetting(name)
	if err == nil && h.Valid(name, b) {
		return "refused", ReasonNotBroken
	}
	good, ok := h.Store.LoadGood(name)
	if !ok || !h.Valid(name, good) {
		return "refused", ReasonNoGood
	}
	if h.Sys.RestoreSetting(name, good) != nil {
		return "failed", ReasonRestore
	}
	return "done", ""
}

// Run is the heal part of every run: the settings files' audit and good copies, tier 3, the
// automatic tier 1. It returns the published part.
func (h *Healer) Run(sys System, now int64) Heal {
	s := h.Store.LoadHeal()
	if !s.Policy.Valid() {
		s.Policy = DefaultPolicy()
	}
	out := Heal{Settings: h.settings(&s, now)}
	n := h.Sys.Nmbd()
	out.Nmbd = n.Active
	h.tier3(&s, n, now)
	h.autoRestart(&s, sys, now)
	_ = h.Store.SaveHeal(s)
	out.Policy, out.Rollback, out.History = s.Policy, s.Rollback, slices.Clone(s.History)
	if out.Rollback == "" {
		out.Rollback = RollNone
	}
	if out.History == nil {
		out.History = []Event{}
	}
	return out
}

// settings checks each file and keeps a copy of each that passes (when it changed).
func (h *Healer) settings(s *HealState, now int64) []Setting {
	out := make([]Setting, 0, len(SettingsFiles()))
	if s.GoodAt == nil {
		s.GoodAt = map[string]int64{}
	}
	for _, name := range SettingsFiles() {
		st := Setting{File: name, State: SetMissing}
		b, err := h.Sys.ReadSetting(name)
		switch {
		case err != nil && errors.Is(err, os.ErrNotExist):
		case err != nil || !h.Valid(name, b):
			st.State = SetBroken
		default:
			st.State = SetOK
			h.keepGood(s, name, b, now)
		}
		_, st.Good = h.Store.LoadGood(name)
		if st.Good {
			st.GoodAt = s.GoodAt[name]
		}
		out = append(out, st)
	}
	return out
}

// keepGood stores b as name's good copy when it differs from the kept one, and notes when.
func (h *Healer) keepGood(s *HealState, name string, b []byte, now int64) {
	if old, ok := h.Store.LoadGood(name); ok && bytes.Equal(old, b) {
		return
	}
	if h.Store.SaveGood(name, b) == nil {
		s.GoodAt[name] = now
	}
}

// tier3 puts nmbd.previous back once when nmbd crash-loops. A healthy nmbd clears the mark, so
// a later crash loop of a later update may roll back again.
func (h *Healer) tier3(s *HealState, n NmbdState, now int64) {
	if n.Active == "active" {
		if s.Rollback == RollNoPrevious || s.Rollback == RollFailed {
			s.Rollback = RollNone
		}
		return
	}
	if !n.CrashLoop() || s.Rollback == RollNoPrevious || s.Rollback == RollFailed {
		return
	}
	e := Event{At: now, Tier: 3, Action: "nmbd_rollback", Target: "nmbd", By: ByAuto, Result: "done"}
	switch err := h.Sys.Rollback(); {
	case errors.Is(err, ErrNoPrevious):
		s.Rollback, e.Result, e.Reason = RollNoPrevious, "refused", ReasonNoPrevious
	case err != nil:
		s.Rollback, e.Result, e.Reason = RollFailed, "failed", ReasonRollback
	default:
		s.Rollback = RollDone
	}
	h.note(s, e)
}

// autoRestart records each new failure of a unit and, when the policy is on, restarts a unit
// that failed Failures times within Minutes (at most maxAutoPerDay times a day). Its failures
// are then cleared, so the next restart needs Failures new ones.
func (h *Healer) autoRestart(s *HealState, sys System, now int64) {
	if s.Fails == nil {
		s.Fails = map[string][]Failure{}
	}
	if s.Autos == nil {
		s.Autos = map[string][]int64{}
	}
	window := int64(s.Policy.Minutes) * 60
	for _, u := range Units() {
		fs := keepSince(s.Fails[u], now-window)
		if mark, failed := h.Sys.FailedSince(u); failed && !slices.ContainsFunc(fs, func(f Failure) bool { return f.Mark == mark }) {
			fs = append(fs, Failure{Mark: mark, At: now})
		}
		s.Fails[u] = fs
		autos := keepTimes(s.Autos[u], now-day)
		s.Autos[u] = autos
		if !s.Policy.On || len(fs) < s.Policy.Failures {
			continue
		}
		e := Event{At: now, Tier: 1, Action: ActRestart, Target: u, By: ByAuto, Result: "done"}
		switch {
		case len(autos) >= maxAutoPerDay:
			e.Result, e.Reason = "refused", "daily_limit"
		case sys.Restart(u) != nil:
			e.Result, e.Reason = "failed", ReasonRestart
		}
		h.note(s, e)
		if e.Result != "refused" {
			s.Autos[u] = append(autos, now)
		}
		s.Fails[u] = nil // the next step, or the next note of the limit, needs Failures new ones
	}
}

func keepSince(fs []Failure, since int64) []Failure {
	var out []Failure
	for _, f := range fs {
		if f.At > since {
			out = append(out, f)
		}
	}
	return out
}

func keepTimes(ts []int64, since int64) []int64 {
	var out []int64
	for _, t := range ts {
		if t > since {
			out = append(out, t)
		}
	}
	return out
}

// StrictKV checks a settings file of "key = value" lines strictly: at least one line, every
// line a key of keys given once, each value passing check; no other line.
func StrictKV(b []byte, keys []string, check func(key, value string) bool) bool {
	if len(b) == 0 || len(b) > settingMax || !bytes.HasSuffix(b, []byte("\n")) {
		return false
	}
	seen := map[string]bool{}
	for _, line := range bytes.Split(b[:len(b)-1], []byte("\n")) {
		k, v, ok := bytes.Cut(line, []byte(" = "))
		key := string(k)
		if !ok || seen[key] || !slices.Contains(keys, key) || !check(key, string(v)) {
			return false
		}
		seen[key] = true
	}
	return true
}
