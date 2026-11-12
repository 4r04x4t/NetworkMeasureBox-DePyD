package fakeexec

import (
	"context"
	"slices"

	"nmb/platform"
)

// Daemon is the registry row of a tool that is started, not run (daemons.json, or P-04's profile
// for an engine; F-04d 4.0.6): the user and group it runs as, the ambient capabilities it may
// get, and the names of the descriptors it may be handed.
type Daemon struct {
	User  string
	Group string
	Caps  []string
	Files []string
}

// Starter makes the process of a start that passed every check. fakesup (part F-06f) gives one
// that re-executes the test binary in a daemon role, so a real pidfd exists.
type Starter func(ctx context.Context, c Call, opts platform.StartOpts) (platform.Process, error)

// WithDaemon registers a tool that may be started, with its registry row.
func WithDaemon(tool platform.ToolID, d Daemon) Option {
	return func(r *Runner) { r.daemons[tool] = d }
}

// WithStarter sets what makes the process of a start.
func WithStarter(s Starter) Option { return func(r *Runner) { r.starter = s } }

// Start checks a long-running child as the real runner does (F-04d 4.0.6; O-F04-455, the
// settlement of O-F04-383): the tool is found by the profile; the (tool, args) pair was recorded
// as a start; User and Group are the registry's; Caps and the names of ExtraFiles are within the
// registry's; Env as for Run. A done context refuses the start. ctx bounds the start only, never
// the child's life: the caller ends the child through its pidfd. Then the Starter makes the
// process; without one the start fails the test.
func (r *Runner) Start(ctx context.Context, tool platform.ToolID, args []string, opts platform.StartOpts) (platform.Process, error) {
	if err := checkArgs("start", tool, args); err != nil {
		return platform.Process{}, err
	}
	env, err := r.checkEnv("start", tool, opts.Env)
	if err != nil {
		return platform.Process{}, err
	}
	t, err := r.lookup("start", tool)
	if err != nil {
		return platform.Process{}, err
	}
	if err := r.checkDaemon(tool, opts); err != nil {
		return platform.Process{}, err
	}
	c := Call{Start: true, Tool: tool, Args: slices.Clone(args), Env: env, StdinClosed: true, Path: t.Path}
	if a, ok := r.record(c); !ok || a.Behaviour != BehaviourStarted {
		r.tb.Errorf("fakeexec: no recorded start of %s %q", tool, args)
		return platform.Process{}, runErr("start", tool, CodeInternal, "no recorded start")
	}
	if err := ctxErr(ctx, "start", tool, "the deadline passed before the start"); err != nil {
		return platform.Process{}, err
	}
	if r.starter == nil {
		r.tb.Errorf("fakeexec: Start of %s without a Starter (fakesup, F-06f)", tool)
		return platform.Process{}, runErr("start", tool, CodeInternal, "no starter")
	}
	return r.starter(ctx, c, opts)
}

// checkDaemon refuses options the registry does not allow, before anything starts.
func (r *Runner) checkDaemon(tool platform.ToolID, opts platform.StartOpts) error {
	d, ok := r.daemons[tool]
	if !ok {
		return runErr("start", tool, CodeInvalid, "not a registered daemon")
	}
	if opts.User != d.User || opts.Group != d.Group {
		return runErr("start", tool, CodeInvalid, "user or group is not the registry's")
	}
	for _, c := range opts.Caps {
		if !slices.Contains(d.Caps, c) {
			return runErr("start", tool, CodeInvalid, "capability "+c+" is not in the registry")
		}
	}
	for _, f := range opts.ExtraFiles {
		if f == nil || !slices.Contains(d.Files, f.Name()) {
			return runErr("start", tool, CodeInvalid, "a descriptor the registry does not name")
		}
	}
	return nil
}
