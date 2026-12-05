//go:build !router

// Package ookla is the Ookla engine of the general build (package M-10, brief M-10): it runs
// Ookla's own closed program (the official Speedtest CLI) once per test and reads its JSON
// result. There is no native Ookla client (D-04): NMB never recreates Ookla's program or
// protocol, never ships the program (D-05) and starts nothing of Ookla's before the owner's
// acceptance for the installed program version and archive hash (4.1, D-06). Before every start
// the program file's SHA-256 is checked against the pin recorded at install (4.2). One run is
// one program start, never a retry, never a stand-in (KF-0225, KF-0092), except the owner's
// server failover (OOKLA-FAILOVER, 2026-12-04): a chosen server that fails on its side is
// followed by the next id of the list, then the program's choice, at most MaxTries starts. Ookla's refusal (exit
// 173 or "Limit reached") is handed to the runner's refusal pause and stored as failed, never as
// a lower speed (D-09, KF-0226). The router build does not link it (D-01, G-M10-4).
package ookla

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"time"

	"nmb/internal/speed"
)

// Code is the engine code (F-04b engine list).
const Code = "ookla"

// EngineVersion is the engine's record version (a row's engine_version names the program's).
const EngineVersion = "m10.1"

// Limits of one run (brief 4.3, M10-L6; † values of the brief).
const (
	runDeadline = 120 * time.Second
	killGrace   = 2 * time.Second
	stdoutMax   = 256 << 10
	stderrMax   = 64 << 10
	messageMax  = 300
	programMax  = 16 << 20
	// bound of section 5 with no link maximum known: 10 Gbit/s each way for T = 20 s, + 10 MB.
	// A bound, never an estimate: it is above anything the program can move in its deadline.
	overshootBytes = (10_000_000_000+10_000_000_000)/8*20 + 10_000_000
	runSlack       = 5 * time.Second
)

// Reason codes of this engine (B-07; reason_code is a printable code of the row).
const (
	ReasonRefused        speed.Reason = "ookla_refused"
	ReasonTermsRequired  speed.Reason = "terms_required"
	ReasonServerNotFound speed.Reason = "server_not_found"
	ReasonUnavailable    speed.Reason = "ookla_unavailable"
	ReasonHomeUnwritable speed.Reason = "ookla_home_unwritable"
	ReasonBindMismatch   speed.Reason = "bind_mismatch"
	ReasonNoResult       speed.Reason = "no_result"
	ReasonBadOutput      speed.Reason = "bad_output"
	ReasonNetwork        speed.Reason = "network"
	ReasonEngineError    speed.Reason = "engine_error"
)

// Reasons of an engine that may not start (the runner's error row; LOGFIX 7b: before, both were
// the generic engine_config).
const (
	ReasonTermsNotAccepted speed.Reason = "ookla_terms_not_accepted"
	ReasonNotInstalled     speed.Reason = "ookla_not_installed"
)

// startError is a refusal to start with its row reason.
type startError struct {
	reason speed.Reason
	text   string
}

func (e *startError) Error() string { return e.text }

// ConfigReason is the reason of the row the runner writes for it.
func (e *startError) ConfigReason() speed.Reason { return e.reason }

// ErrTermsRequired means no valid acceptance for the installed program (4.1); nothing starts.
var ErrTermsRequired error = &startError{ReasonTermsNotAccepted, "ookla: the owner's acceptance for this program version is required"}

// ErrUnavailable means no program, an unpinned one or one whose hash does not match (4.1, 4.2).
var ErrUnavailable error = &startError{ReasonNotInstalled, "ookla: the program is not installed or not verified"}

// Install is the install record of the program (4.2): where it is, its version, the SHA-256
// of the archive it came from (one of the pins) and of the program file, taken at install.
type Install struct {
	Path    string   // absolute, inside STATE/nmb-ookla/<version>/ (general build; decision 2026-12-03)
	Version string   // e.g. "1.2.0"
	Archive [32]byte // the archive's pinned SHA-256
	SHA256  [32]byte // the program file's SHA-256
}

// Exec runs the program once for a link and a server (0 = the program's choice) and returns
// what it left. The general daemon's Exec asks nmb-ookla.service over its socket (the daemon's
// own filter allows no fork or exec); Local is the service's.
type Exec func(ctx context.Context, iface string, serverID uint32) Output

// Deps are the engine's outside parts.
type Deps struct {
	Install    Install                                   // the install record
	Acceptance Acceptance                                // the owner's acceptance record (B-05)
	Addrs      func(ifname string) ([]netip.Addr, error) // the link's addresses at start (bind check)
	Exec       Exec                                      // one program run
	ServerID   uint32                                    // 0 = the program's choice
	// Fallback (OOKLA-FAILOVER) are the ids tried in order when the chosen server fails on its
	// side; FallbackAuto adds the program's own choice after them. Report, when set, gets
	// every run's tries (the health of each id, the events).
	Fallback     []uint32
	FallbackAuto bool
	Report       func(Report)
	Logf         func(code string) // codes only; nil = none
}

// Engine is the Ookla engine for one job; cur is the server id of the attempt that runs.
type Engine struct {
	deps Deps
	cur  uint32
}

// New returns the engine, or ErrTermsRequired / ErrUnavailable when it may not start at all
// (the runner then writes its engine_config row; no program starts, no Ookla address is asked).
func New(d Deps) (*Engine, error) {
	if err := checkInstall(d.Install); err != nil {
		return nil, err // first: an acceptance cannot be valid for a program that is not there
	}
	if !d.Acceptance.ValidFor(d.Install) {
		return nil, ErrTermsRequired
	}
	if d.Addrs == nil || d.Exec == nil {
		return nil, errors.New("ookla: Addrs and Exec are required")
	}
	return &Engine{deps: d}, nil
}

func checkInstall(in Install) error {
	if in.Path == "" || !filepath.IsAbs(in.Path) || in.SHA256 == ([32]byte{}) || !validVersion(in.Version) {
		return ErrUnavailable
	}
	return nil
}

// Code returns "ookla".
func (e *Engine) Code() string { return Code }

// RunBound is the run's deadline in the runner's job bound.
func RunBound() time.Duration { return runDeadline + killGrace + runSlack }

// Overshoot is the data bound the runner admits a scheduled run against (section 5).
func Overshoot() uint64 { return overshootBytes }

func (e *Engine) log(code string) {
	if e.deps.Logf != nil {
		e.deps.Logf(code)
	}
}

// Run starts the program once and maps its outcome (4.3, 4.7).
func (e *Engine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	if req.Clock == nil {
		return speed.Result{}, errors.New("ookla: Clock is required")
	}
	if !req.Budget.Decided {
		return failed(speed.ReasonBudgetUndecided), nil
	}
	var start []netip.Addr
	if req.Link.Name != "" {
		if !ValidIface(req.Link.Name) {
			return failed(ReasonEngineError), nil
		}
		a, err := e.deps.Addrs(req.Link.Name)
		if err != nil {
			return failed(ReasonEngineError), nil
		}
		start = a
	}
	return e.runPlan(ctx, req.Link.Name, start), nil
}

func failed(r speed.Reason) speed.Result { return speed.Result{Reason: r} }
