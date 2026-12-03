//go:build !router

package ookla

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
)

// Output is what one program run left: its exit code (-1 when it did not exit by itself),
// bounded stdout and stderr, and whether either passed its limit, the deadline or a cancel
// ended it, or why it did not start. It is also the answer of nmb-ookla.service.
type Output struct {
	Exit           int    `json:"exit"`
	Stdout         []byte `json:"stdout"`
	Stderr         []byte `json:"stderr"`
	Overflow       bool   `json:"overflow,omitempty"`
	TimedOut       bool   `json:"timed_out,omitempty"`
	Cancelled      bool   `json:"cancelled,omitempty"`
	StartFailed    bool   `json:"start_failed,omitempty"`
	Unavailable    bool   `json:"unavailable,omitempty"`     // no program or hash mismatch
	HomeUnwritable bool   `json:"home_unwritable,omitempty"` // no run (NF-M10-12)
}

// boundedBuf keeps at most max bytes and remembers that more came.
type boundedBuf struct {
	b    []byte
	max  int
	over bool
}

func (w *boundedBuf) Write(p []byte) (int, error) {
	room := w.max - len(w.b)
	if len(p) > room {
		w.over = true
		if room > 0 {
			w.b = append(w.b, p[:room]...)
		}
		return len(p), nil
	}
	w.b = append(w.b, p...)
	return len(p), nil
}

// exec starts the program once (brief 4.3): fixed argv, the allow-listed environment, stdin
// /dev/null, its own process group; on the deadline or a cancel the group gets SIGTERM, then
// SIGKILL after the grace time.
func (l *Local) exec(ctx context.Context, args []string) Output {
	rctx, cancel := l.Clock.WithTimeout(ctx, l.deadline)
	defer cancel()
	cmd := exec.Command(l.Install.Path, args...) // #nosec G204 -- the pinned, hash-checked program; fixed argv, no shell
	cmd.Env = env(l.Home, l.TmpDir)
	cmd.Dir = l.Home
	out, errb := &boundedBuf{max: stdoutMax}, &boundedBuf{max: stderrMax}
	cmd.Stdout, cmd.Stderr = out, errb // a nil Stdin reads the null device
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.WaitDelay = l.grace // a child holding the pipes cannot hold Wait
	if err := cmd.Start(); err != nil {
		l.log("ookla_start_failed") // EPERM under a filter that refuses fork and execve
		return Output{Exit: -1, StartFailed: true}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-rctx.Done():
		pg := -cmd.Process.Pid
		_ = syscall.Kill(pg, syscall.SIGTERM)
		t, stop := l.Clock.WithTimeout(context.Background(), l.grace)
		select {
		case err = <-done:
		case <-t.Done():
			_ = syscall.Kill(pg, syscall.SIGKILL)
			err = <-done
		}
		stop()
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // nothing of the group outlives a run
	o := Output{Exit: exitCode(err), Stdout: out.b, Stderr: errb.b, Overflow: out.over || errb.over}
	o.Cancelled = ctx.Err() != nil
	o.TimedOut = !o.Cancelled && rctx.Err() != nil
	return o
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Exited() {
			return ws.ExitStatus()
		}
	}
	return -1
}
