// Package fakeexec is the recorded command runner of the test bed (brief F-06 5.3.3): the
// platform.Runner of F-04d 4.0.6 (asserted at compile time), whose answers are keyed by (tool id,
// arguments) (O-F04-455), each with the record and command it was captured from. An unknown call
// fails the test; there is no default success. Tool lookup follows a fakesys profile as the real
// runner's lookup does (F-04d 4.0.6, T-CAP-3): a tool the profile lacks, and a tool only outside
// the candidate folders, is not found (unsupported, needs the tool id).
//
// Start checks a long-running child's options against a daemon registry and hands the process
// itself to a Starter (fakesup, part F-06f); without one a start fails the test.
package fakeexec

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"nmb/internal/testbed/fakesys"
	"nmb/platform"
)

// The fake implements the contract's Runner (KF-0074: a changed interface breaks this build).
var _ platform.Runner = (*Runner)(nil)

// Error codes of F-04d 4.0.5 that a run can give.
const (
	CodeUnsupported = "unsupported"
	CodePermission  = "permission"
	CodeTimeout     = "timeout"
	CodeToolFailed  = "tool_failed"
	CodeInvalid     = "invalid"
	CodeInternal    = "internal"
)

// Limits of the runner (F-04d 4.0.6).
const (
	MaxOutputLimit = 1 << 20
	MaxStdin       = 1 << 20
	stderrKept     = 1 << 10
)

// langC is the one variable every tool gets (F-04d 4.0.6: environment cleared except LANG=C).
const langC = "LANG=C"

// CandidateDirs are the folders the real runner's candidate paths lie in (F-04d 4.0.6, in that
// order): a tool directly in one of the first four, or anywhere below /usr/libexec (the
// contract's "/usr/libexec/..."). PATH is never used.
func CandidateDirs() []string {
	return []string{"/usr/sbin", "/sbin", "/usr/bin", "/bin", "/usr/libexec/..."}
}

// inCandidateFolder reports whether a profile's tool path is one the real runner could find:
// absolute and clean, directly in a listed folder or below /usr/libexec.
func inCandidateFolder(p string) bool {
	if !path.IsAbs(p) || path.Clean(p) != p {
		return false
	}
	for _, d := range CandidateDirs() {
		if base, below := strings.CutSuffix(d, "/..."); below && strings.HasPrefix(p, base+"/") {
			return true
		}
		if path.Dir(p) == d {
			return true
		}
	}
	return false
}

// Call is one call the code under test made.
type Call struct {
	Start       bool // a Start, not a Run
	Tool        platform.ToolID
	Args        []string
	Env         []string // the environment the tool gets: LANG=C, then the allowed entries
	Stdin       []byte
	StdinClosed bool   // Run without Stdin: the tool's stdin is closed
	Path        string // the path the profile gives, "" when the record names none
}

// Runner is the fake Runner.
type Runner struct {
	tb      testing.TB
	profile fakesys.Profile
	mu      sync.Mutex
	answers map[string]Response
	env     map[platform.ToolID][]string
	daemons map[platform.ToolID]Daemon
	starter Starter
	mask    func([]byte) []byte
	calls   []Call
}

// Option sets a Runner up.
type Option func(*Runner)

// WithAllowedEnv names the environment variables a tool may get (tools.json's list).
func WithAllowedEnv(tool platform.ToolID, names ...string) Option {
	return func(r *Runner) { r.env[tool] = append(r.env[tool], names...) }
}

// WithMasker sets the stderr masker (C-04's). Without one, a tool_failed error carries no
// stderr at all (O-F04-456: never passed through unmasked).
func WithMasker(m func([]byte) []byte) Option { return func(r *Runner) { r.mask = m } }

// New returns a runner for one profile with recorded answers. Two answers for one (tool, args)
// pair fail the test: one call has one recorded answer.
func New(t testing.TB, profile fakesys.Profile, answers []Response, opts ...Option) *Runner {
	t.Helper()
	r := &Runner{tb: t, profile: profile, answers: map[string]Response{},
		env: map[platform.ToolID][]string{}, daemons: map[platform.ToolID]Daemon{}}
	for _, a := range answers {
		if err := a.validate(); err != nil {
			t.Fatalf("fakeexec: %v", err)
		}
		k := callKey(a.Tool, a.Args)
		if prev, dup := r.answers[k]; dup {
			t.Fatalf("fakeexec: two answers for %s %q (%s; %s)", a.Tool, a.Args, prev.Source, a.Source)
		}
		r.answers[k] = a
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

// callKey is the tool id, the number of arguments and the arguments, so no two argument lists
// share a key (no arguments and one empty argument differ). Arguments hold no NUL.
func callKey(tool platform.ToolID, args []string) string {
	return string(tool) + "\x00" + strconv.Itoa(len(args)) + "\x00" + strings.Join(args, "\x00")
}

// Calls returns the calls made so far.
func (r *Runner) Calls() []Call {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

func runErr(op string, tool platform.ToolID, code, reason string) *platform.Error {
	return &platform.Error{Op: op, Object: string(tool), Code: code, Reason: reason}
}

// Run answers one call from the recorded answers.
func (r *Runner) Run(ctx context.Context, tool platform.ToolID, args []string, opts platform.RunOpts) (platform.RunResult, error) {
	env, err := r.checkRunOpts(tool, args, opts)
	if err != nil {
		return platform.RunResult{}, err
	}
	t, err := r.lookup("run", tool)
	if err != nil {
		return platform.RunResult{}, err
	}
	a, ok := r.record(Call{Tool: tool, Args: slices.Clone(args), Env: env, Stdin: slices.Clone(opts.Stdin),
		StdinClosed: opts.Stdin == nil, Path: t.Path})
	if !ok || a.Behaviour == BehaviourStarted {
		r.tb.Errorf("fakeexec: no recorded answer for running %s %q", tool, args)
		return platform.RunResult{}, runErr("run", tool, CodeInternal, "no recorded answer")
	}
	if err := ctxErr(ctx, "run", tool, "the deadline passed before the tool ran"); err != nil {
		return platform.RunResult{}, err
	}
	return r.answer(ctx, tool, a, opts)
}

// record keeps the call and returns its recorded answer.
func (r *Runner) record(c Call) (Response, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, c)
	a, ok := r.answers[callKey(c.Tool, c.Args)]
	return a, ok
}

// ctxErr maps a done context as the real runner does: a passed deadline is the platform error
// timeout; a cancellation is the caller's own act and comes back as context.Canceled, never as
// a platform error.
func ctxErr(ctx context.Context, op string, tool platform.ToolID, reason string) error {
	switch err := ctx.Err(); {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return runErr(op, tool, CodeTimeout, reason)
	default:
		return fmt.Errorf("%s %s: %w", op, tool, err)
	}
}

func (r *Runner) checkRunOpts(tool platform.ToolID, args []string, opts platform.RunOpts) ([]string, error) {
	if opts.MaxOutput < 0 || opts.MaxOutput > MaxOutputLimit || len(opts.Stdin) > MaxStdin {
		return nil, runErr("run", tool, CodeInvalid, "output limit or stdin out of range")
	}
	if err := checkArgs("run", tool, args); err != nil {
		return nil, err
	}
	return r.checkEnv("run", tool, opts.Env)
}

func checkArgs(op string, tool platform.ToolID, args []string) error {
	for _, a := range args {
		if strings.ContainsRune(a, 0) {
			return runErr(op, tool, CodeInvalid, "an argument holds NUL")
		}
	}
	return nil
}

// checkEnv returns the environment the tool gets (F-04d 4.0.6, O-F04-384): LANG=C, then the
// entries whose names tools.json allows for the tool. LANG itself cannot be changed.
func (r *Runner) checkEnv(op string, tool platform.ToolID, entries []string) ([]string, error) {
	env := []string{langC}
	for _, kv := range entries {
		name, _, hasValue := strings.Cut(kv, "=")
		switch {
		case !hasValue || name == "":
			return nil, runErr(op, tool, CodeInvalid, "environment entry without NAME=")
		case name == "LANG":
			return nil, runErr(op, tool, CodeInvalid, "LANG is always C")
		case !slices.Contains(r.env[tool], name):
			return nil, runErr(op, tool, CodeInvalid, "environment name "+name+" not allowed")
		}
		env = append(env, kv)
	}
	return env, nil
}

// lookup finds the tool in the profile as the real runner does. The real runner tries only the
// candidate paths, so a tool the profile lacks and a tool that lies only outside the candidate
// folders get the same answer: unsupported, needs the tool id, with no word of a folder it never
// looked in. permission is for a found tool that fails the owner and mode check (the profile's
// Unsafe) or cannot be run (BehaviourNotExecutable).
func (r *Runner) lookup(op string, tool platform.ToolID) (fakesys.Tool, error) {
	t, ok := r.profile.Tool(string(tool))
	if !ok || (t.Path != "" && !inCandidateFolder(t.Path)) {
		e := runErr(op, tool, CodeUnsupported, "tool not found")
		e.Needs = string(tool)
		return fakesys.Tool{ID: string(tool)}, e
	}
	if t.Unsafe != "" {
		return t, runErr(op, tool, CodePermission, "found at "+t.Path+", refused: "+t.Unsafe)
	}
	return t, nil
}

func (r *Runner) answer(ctx context.Context, tool platform.ToolID, a Response, opts platform.RunOpts) (platform.RunResult, error) {
	switch a.Behaviour {
	case BehaviourHang:
		<-ctx.Done()
		return platform.RunResult{ExitCode: -1}, ctxErr(ctx, "run", tool, "deadline passed; process group killed")
	case BehaviourNotExecutable:
		return platform.RunResult{}, runErr("run", tool, CodePermission, "not executable")
	}
	limit := opts.MaxOutput
	if limit == 0 {
		limit = MaxOutputLimit
	}
	stdout, stderr, err := a.Streams()
	if err != nil {
		return platform.RunResult{}, runErr("run", tool, CodeInternal, err.Error())
	}
	res := platform.RunResult{ExitCode: a.Exit, Duration: a.duration()}
	res.Stdout, res.Truncated = cut(stdout, limit)
	var tr bool
	res.Stderr, tr = cut(stderr, limit)
	res.Truncated = res.Truncated || tr
	if a.Behaviour == BehaviourKilled {
		// Ended by a signal: no exit status (-1, as os.ProcessState.ExitCode gives). Like any
		// other failed run it is an error only when the caller asks for one (F-04d 4.0.6).
		res.ExitCode = -1
	}
	if opts.FailOnExit && res.ExitCode != 0 {
		return res, runErr("run", tool, CodeToolFailed, r.failReason(res, a.Behaviour == BehaviourKilled))
	}
	return res, nil
}

// failReason is the exit code (or the signal) and, only with a masker, at most 1 KiB of masked
// stderr.
func (r *Runner) failReason(res platform.RunResult, killed bool) string {
	reason := fmt.Sprintf("exit %d", res.ExitCode)
	if killed {
		reason = "killed by a signal"
	}
	if r.mask == nil {
		return reason
	}
	kept, _ := cut(r.mask(res.Stderr), stderrKept)
	return reason + ": " + string(kept)
}

func cut(b []byte, limit int) ([]byte, bool) {
	if len(b) > limit {
		return slices.Clone(b[:limit]), true
	}
	return slices.Clone(b), false
}
