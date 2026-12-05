//go:build !router

package ookla

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"nmb/internal/clock"
)

// Local runs the pinned program on this machine (nmb-ookla.service; brief 4.2, 4.3, 7.1): the
// home is checked, the program's hash is checked before every start, then one run with the
// fixed argv, the allow-listed environment, bounded output and a process-group kill.
type Local struct {
	Install  Install // the program and its hash
	Home     string  // the one home of every run (7.2), owned by the service's user
	TmpDir   string  // a private temporary folder
	Clock    clock.Clock
	deadline time.Duration
	grace    time.Duration
	Logf     func(code string)
}

// NewLocal returns the executor; the paths must be absolute.
func NewLocal(in Install, home, tmp string, c clock.Clock, logf func(string)) (*Local, error) {
	if err := checkInstall(in); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(home) || !filepath.IsAbs(tmp) || c == nil {
		return nil, fmt.Errorf("ookla: absolute home and tmp and a clock are required")
	}
	return &Local{Install: in, Home: home, TmpDir: tmp, Clock: c, deadline: runDeadline, grace: killGrace, Logf: logf}, nil
}

func (l *Local) log(code string) {
	if l.Logf != nil {
		l.Logf(code)
	}
}

// Run is one program run for iface (validated, "" = none) and serverID (0 = the program's).
func (l *Local) Run(ctx context.Context, iface string, serverID uint32) Output {
	if iface != "" && !ValidIface(iface) {
		return Output{Exit: -1, StartFailed: true}
	}
	if err := homeReady(l.Home, l.TmpDir); err != nil {
		l.log("ookla_home_unwritable")
		return Output{Exit: -1, HomeUnwritable: true}
	}
	if err := verifyProgram(l.Install); err != nil {
		l.log("ookla_hash_mismatch")
		return Output{Exit: -1, Unavailable: true}
	}
	return l.exec(ctx, argv(iface, serverID))
}

// homeReady: the home exists (made 0700 when missing) and is writable; else no run (NF-M10-12).
func homeReady(home, tmp string) error {
	for _, d := range []string{filepath.Join(home, ".config"), tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("ookla: home: %w", err)
		}
	}
	f, err := os.CreateTemp(home, ".w")
	if err != nil {
		return fmt.Errorf("ookla: home: %w", err)
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

// Servers runs the program's server list once (no test; the same home and hash checks as Run).
func (l *Local) Servers(ctx context.Context) Output {
	if err := homeReady(l.Home, l.TmpDir); err != nil {
		l.log("ookla_home_unwritable")
		return Output{Exit: -1, HomeUnwritable: true}
	}
	if err := verifyProgram(l.Install); err != nil {
		l.log("ookla_hash_mismatch")
		return Output{Exit: -1, Unavailable: true}
	}
	return l.exec(ctx, serversArgv())
}
