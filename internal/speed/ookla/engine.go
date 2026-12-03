//go:build !router

// Package ookla is the Ookla engine of the general build (package M-10, brief M-10): it runs
// Ookla's own closed program (the official Speedtest CLI) once per test and reads its JSON
// result. There is no native Ookla client (D-04): NMB never recreates Ookla's program or
// protocol, never ships the program (D-05) and starts nothing of Ookla's before the owner's
// acceptance for the installed program version and archive hash (4.1, D-06). Before every start
// the program file's SHA-256 is checked against the pin recorded at install (4.2). One run is
// one program start, never a retry, never a stand-in (KF-0225, KF-0092). Ookla's refusal (exit
// 173 or "Limit reached") is handed to the runner's refusal pause and stored as failed, never as
// a lower speed (D-09, KF-0226). The router build does not link it (D-01, G-M10-4).
package ookla

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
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

// ErrTermsRequired: no valid acceptance for the installed program (4.1); nothing starts.
var ErrTermsRequired = errors.New("ookla: the owner's acceptance for this program version is required")

// ErrUnavailable: no program, an unpinned one or one whose hash does not match (4.1, 4.2).
var ErrUnavailable = errors.New("ookla: the program is not installed or not verified")

// Install is the install record of the program (4.2): where it is, its version, the SHA-256
// of the archive it came from (one of the pins) and of the program file, taken at install.
type Install struct {
	Path    string   // absolute, inside STATE/thirdparty/ookla/<version>/
	Version string   // e.g. "1.2.0"
	Archive [32]byte // the archive's pinned SHA-256
	SHA256  [32]byte // the program file's SHA-256
}

// Deps are the engine's outside parts.
type Deps struct {
	Home       string                                    // STATE/speed/ookla: one home for every caller (7.2)
	TmpDir     string                                    // a private, wiped temporary folder
	Install    Install                                   // the install record
	Acceptance Acceptance                                // the owner's acceptance record (B-05)
	Addrs      func(ifname string) ([]netip.Addr, error) // the link's addresses at start (bind check)
	ServerID   uint32                                    // 0 = the program's choice
	Logf       func(code string)                         // codes only; nil = none
}

// Engine is the Ookla engine for one job.
type Engine struct {
	deps Deps
	tm   timing
}

type timing struct{ deadline, grace time.Duration }

// New returns the engine, or ErrTermsRequired / ErrUnavailable when it may not start at all
// (the runner then writes its engine_config row; no program starts, no Ookla address is asked).
func New(d Deps) (*Engine, error) {
	if !d.Acceptance.ValidFor(d.Install) {
		return nil, ErrTermsRequired
	}
	if err := checkInstall(d.Install); err != nil {
		return nil, err
	}
	if d.Home == "" || !filepath.IsAbs(d.Home) || d.TmpDir == "" || !filepath.IsAbs(d.TmpDir) || d.Addrs == nil {
		return nil, errors.New("ookla: Home, TmpDir and Addrs are required")
	}
	return &Engine{deps: d, tm: timing{deadline: runDeadline, grace: killGrace}}, nil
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
	if err := homeReady(e.deps.Home); err != nil {
		e.log("ookla_home_unwritable")
		return failed(ReasonHomeUnwritable), nil
	}
	if err := verifyProgram(e.deps.Install); err != nil {
		e.log("ookla_hash_mismatch")
		return failed(ReasonUnavailable), nil
	}
	var start []netip.Addr
	if req.Link.Name != "" {
		if !validIface(req.Link.Name) {
			return failed(ReasonEngineError), nil
		}
		a, err := e.deps.Addrs(req.Link.Name)
		if err != nil {
			return failed(ReasonEngineError), nil
		}
		start = a
	}
	args := argv(req.Link.Name, e.deps.ServerID)
	out := e.exec(ctx, req, args)
	return e.finish(out, req.Link.Name, start), nil
}

func failed(r speed.Reason) speed.Result { return speed.Result{Reason: r} }

// homeReady: the home exists (made 0700 when missing) and is writable; else no run (NF-M10-12).
func homeReady(home string) error {
	if err := os.MkdirAll(filepath.Join(home, ".config"), 0o700); err != nil {
		return fmt.Errorf("ookla: home: %w", err)
	}
	f, err := os.CreateTemp(home, ".w")
	if err != nil {
		return fmt.Errorf("ookla: home: %w", err)
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}
