// Package platform holds the platform interfaces and types of F-04d (4.16 at 11f8cd9). This
// first part is the system-tool runner of 4.0.6 and the platform error of 4.0.5.
//
// Types-only part written by F-06a under O-F04-431/-454; C-05 (clock) and N-01/N-02 (platform)
// add the implementations without changing these declarations.
//
// No tool is run here: the real Runner is nmb/platform/linux/exec (F-04d 4.0.6, the only product
// package that imports os/exec); the test bed's fakeexec implements Runner for tests.
package platform

import (
	"context"
	"io"
	"os"
	"time"
)

// ToolID is an id of spec/platform/tools.json, never a path (F-04d 4.0.6).
type ToolID string

// Runner runs the system tools that remain (F-04d 4.0.6 "How a tool is run" and "Starting a
// long-running child"; 4.16).
type Runner interface {
	Run(ctx context.Context, tool ToolID, args []string, opts RunOpts) (RunResult, error)
	Start(ctx context.Context, tool ToolID, args []string, opts StartOpts) (Process, error)
}

// RunOpts are the options of Run (F-04d 4.0.6). FailOnExit is the explicit flag O-F04-384 asks
// for ("tool_failed when opts asks for it", which 4.0.6 gives no field): with it a non-zero exit
// is the error tool_failed, without it the caller reads ExitCode. A nil Stdin means stdin is
// closed (O-F04-384 point 1).
type RunOpts struct {
	Stdin      []byte // at most 1 MiB; nil: stdin closed
	MaxOutput  int    // at most 1 MiB; 0: the default of 1 MiB
	Env        []string
	FailOnExit bool
}

// RunResult is what a finished tool did (F-04d 4.0.6).
type RunResult struct {
	ExitCode  int
	Stdout    []byte
	Stderr    []byte
	Truncated bool
	Duration  time.Duration
}

// StartOpts are the options of Start (F-04d 4.0.6, "Starting a long-running child"). The Go
// types of the pipes and descriptors are F-06's settlement of O-F04-383: Stdout and Stderr are
// writers (nil: discarded), ExtraFiles are passed as descriptors 3, 4, ... and each is checked
// by its Name() against the descriptors the registry names.
type StartOpts struct {
	User       string
	Group      string
	Caps       []string
	Stdout     io.Writer
	Stderr     io.Writer
	ExtraFiles []*os.File
	Env        []string
}

// Process is a started child (F-04d 4.0.6): its pidfd and pid.
type Process struct {
	Pidfd int
	Pid   int
}

// Error is the platform error (F-04d 4.0.5 and 4.16): the operation, the object, a code of
// spec/platform/errors.json, and the errno, reason and needed capability where known.
type Error struct {
	Op, Object, Code, Errno, Reason, Needs string
}

// Error renders the error for logs; the code, never the text, is what callers decide on.
func (e *Error) Error() string {
	s := e.Op + " " + e.Object + ": " + e.Code
	if e.Errno != "" {
		s += " (" + e.Errno + ")"
	}
	if e.Reason != "" {
		s += ": " + e.Reason
	}
	if e.Needs != "" {
		s += " (needs " + e.Needs + ")"
	}
	return s
}
