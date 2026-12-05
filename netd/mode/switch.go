package mode

import (
	"context"
	"errors"
	"time"

	"nmb/internal/clock"
	"nmb/netd/link"
)

// States of the mode (brief 3.2).
const (
	StateStarting = "starting"
	StateOK       = "ok"
	StateFailed   = "failed"
)

// Reasons and codes (brief 3.9, 7.9).
const (
	ReasonStartup  = "startup"
	ReasonManual   = "manual"
	ReasonAuto     = "auto"
	ReasonRevert   = "revert"
	ReasonRollback = "rollback"
	ReasonSetting  = "setting"

	CodeInvalid        = "invalid_plan"
	CodePending        = "confirm_pending"
	CodeAutoRefused    = "auto_not_allowed"
	CodeApplyFailed    = "rules_failed"
	CodeRollbackFailed = "rollback_failed"
	CodeUnknownChange  = "unknown_change"
)

// Deadline bounds of a timed change (brief 7.3; owner default Q2: 300 s).
const (
	DefaultDeadline = 300 * time.Second
	MinDeadline     = 60 * time.Second
	MaxDeadline     = 900 * time.Second
)

// Applier builds a mode; it is N-01's and N-02's work behind one face.
type Applier interface {
	Checkpoint(ctx context.Context) (any, error)
	Apply(ctx context.Context, mode string) error
	Rollback(ctx context.Context, saved any) error
}

// Store keeps the pending record across a restart.
type Store interface {
	Load() (*Pending, error) // nil, nil: nothing pending
	Save(p Pending) error
	Clear() error
}

// Request is a person's switch (netd.mode.set).
type Request struct {
	Mode     string
	Channel  string
	ChangeID string
	Deadline time.Duration // 0: the default
}

// Result answers a request.
type Result struct {
	Applied   bool   `json:"applied"`
	Code      string `json:"reason,omitempty"`
	ConfirmBy int64  `json:"confirm_by_ts,omitempty"`
}

// Last is the newest switch.
type Last struct {
	From   string `json:"from,omitempty"`
	To     string `json:"to"`
	Reason string `json:"reason"`
	Result string `json:"result"`
	Code   string `json:"code,omitempty"`
}

// Status is the mode part of netd's status.
type Status struct {
	Active  string       `json:"active"`
	State   string       `json:"state"`
	Last    *Last        `json:"last_switch,omitempty"`
	Pending *PendingView `json:"pending_confirm,omitempty"`
}

// PendingView is the status form of a pending change.
type PendingView struct {
	ChangeID string `json:"change_id"`
	Target   string `json:"target"`
	LeftMs   int64  `json:"left_ms"`
}

// Switcher owns the mode; one goroutine calls it.
type Switcher struct {
	Applier Applier
	Store   Store
	Boot    string       // boot id
	Wall    func() int64 // wall clock, unix seconds (records only)
	Logf    func(format string, args ...any)

	active   string
	state    string
	last     *Last
	pending  *Pending
	deadline clock.Mono
}

// Valid reports a known mode.
func Valid(m string) bool {
	return m == link.ModeStandalone || m == link.ModeRouter || m == link.ModeBridge
}

// Status is the current status.
func (s *Switcher) Status(now clock.Mono) Status {
	st := Status{Active: s.active, State: s.state, Last: s.last}
	if s.pending != nil {
		st.Pending = &PendingView{ChangeID: s.pending.ChangeID, Target: s.pending.Target, LeftMs: s.deadline.Sub(now).Milliseconds()}
	}
	return st
}

// Active is the running mode.
func (s *Switcher) Active() string { return s.active }

// Start takes over at netd's start. A change still pending from the last run was not
// confirmed: the previous mode is applied (brief 3.10, F-04a 3.10.5).
func (s *Switcher) Start(ctx context.Context, running string) {
	s.state, s.active = StateStarting, running
	if !Valid(running) {
		s.active = link.ModeStandalone
	}
	p, err := s.Store.Load()
	switch {
	case err != nil:
		s.logf("netd mode: pending record unreadable (%v): reverting to standalone", err)
		s.revertTo(ctx, link.ModeStandalone)
	case p != nil:
		s.logf("netd mode: change %s was not confirmed before the restart: reverting", p.ChangeID)
		s.revertTo(ctx, p.Previous)
	default:
		s.state = StateOK
	}
}

func (s *Switcher) revertTo(ctx context.Context, prev string) {
	if !Valid(prev) {
		prev = link.ModeStandalone
	}
	s.pending = nil
	if err := s.Store.Clear(); err != nil {
		s.logf("netd mode: clearing the pending record: %v", err)
	}
	s.switchTo(ctx, prev, ReasonRevert)
}

// Request runs a person's switch with a timed confirm.
func (s *Switcher) Request(ctx context.Context, r Request, now clock.Mono) Result {
	d, code := checkRequest(r)
	switch {
	case code != "":
		return Result{Code: code}
	case s.pending != nil:
		return Result{Code: CodePending}
	case r.Mode == s.active && s.state == StateOK:
		return Result{Applied: true}
	}
	p := Pending{Format: PendingFormat, ChangeID: r.ChangeID, Kind: "mode", Previous: s.active, Target: r.Mode, Created: s.wall(), Boot: s.Boot}
	if err := s.Store.Save(p); err != nil {
		return Result{Code: CodeInvalid}
	}
	if code := s.switchTo(ctx, r.Mode, ReasonManual); code != "" {
		s.clearPending()
		return Result{Code: code}
	}
	s.pending, s.deadline = &p, now.Add(d)
	return Result{Applied: true, ConfirmBy: p.Created + int64(d/time.Second)}
}

func checkRequest(r Request) (time.Duration, string) {
	d := r.Deadline
	if d == 0 {
		d = DefaultDeadline
	}
	if !Valid(r.Mode) || !ValidChangeID(r.ChangeID) || d < MinDeadline || d > MaxDeadline {
		return 0, CodeInvalid
	}
	return d, ""
}

// Confirm keeps a pending change.
func (s *Switcher) Confirm(id string) error {
	if s.pending == nil || s.pending.ChangeID != id {
		return errors.New(CodeUnknownChange)
	}
	s.clearPending()
	return nil
}

func (s *Switcher) clearPending() {
	s.pending = nil
	if err := s.Store.Clear(); err != nil {
		s.logf("netd mode: clearing the pending record: %v", err)
	}
}

// Tick reverts a change whose deadline passed.
func (s *Switcher) Tick(ctx context.Context, now clock.Mono) {
	if s.pending == nil || now.Before(s.deadline) {
		return
	}
	s.logf("netd mode: change %s not confirmed in time: back to %s", s.pending.ChangeID, s.pending.Previous)
	s.revertTo(ctx, s.pending.Previous)
}

// Auto acts on N-01's ready candidate. It never enters router or bridge mode by itself and
// never runs while a person's change is pending.
func (s *Switcher) Auto(ctx context.Context, c link.Candidate) string {
	switch {
	case !c.Ready || c.Mode == s.active || s.pending != nil:
		return ""
	case c.Mode != link.ModeStandalone:
		return CodeAutoRefused
	}
	return s.switchTo(ctx, c.Mode, ReasonAuto)
}

// Enter applies a mode the owner's setting chose: network.mode = standalone or router, or
// network.mode = auto's decision (package MODE-AUTO). The setting itself is a timed change, so
// router mode is entered here only on the owner's explicit choice. It never runs while a
// person's timed switch is pending.
func (s *Switcher) Enter(ctx context.Context, mode, reason string) string {
	switch {
	case !Valid(mode):
		return CodeInvalid
	case s.pending != nil:
		return CodePending
	case mode == s.active && s.state == StateOK:
		return ""
	}
	return s.switchTo(ctx, mode, reason)
}

// switchTo applies mode with a checkpoint; a failure is rolled back to the previous mode.
func (s *Switcher) switchTo(ctx context.Context, mode, reason string) string {
	from := s.active
	saved, err := s.Applier.Checkpoint(ctx)
	if err != nil {
		return s.record(from, mode, reason, CodeApplyFailed, s.state)
	}
	err = s.Applier.Apply(ctx, mode)
	if err == nil {
		s.active = mode
		return s.record(from, mode, reason, "", StateOK)
	}
	s.logf("netd mode: %s failed: %v; rolling back to %s", mode, err, from)
	if s.restore(ctx, saved, from) != nil {
		return s.record(from, mode, reason, CodeRollbackFailed, StateFailed)
	}
	return s.record(from, mode, reason, CodeApplyFailed, StateOK)
}

func (s *Switcher) restore(ctx context.Context, saved any, from string) error {
	if err := s.Applier.Rollback(ctx, saved); err != nil {
		s.logf("netd mode: rollback: %v", err)
		return err
	}
	if err := s.Applier.Apply(ctx, from); err != nil {
		s.logf("netd mode: previous mode %s: %v", from, err)
		return err
	}
	return nil
}

func (s *Switcher) record(from, to, reason, code, state string) string {
	l := &Last{From: from, To: to, Reason: reason, Result: "ok", Code: code}
	if code != "" {
		l.Result = "failed"
	}
	s.last, s.state = l, state
	return code
}

func (s *Switcher) wall() int64 {
	if s.Wall == nil {
		return 0
	}
	return s.Wall()
}

func (s *Switcher) logf(f string, a ...any) {
	if s.Logf != nil {
		s.Logf(f, a...)
	}
}
