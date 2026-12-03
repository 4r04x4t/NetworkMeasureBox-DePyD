//go:build !router

package ookla

import (
	"context"
	"errors"
	"os/exec"
	"syscall"

	"nmb/internal/speed"
)

// output is what one program start left: its exit code (-1 when it did not exit by itself),
// bounded stdout and stderr, and whether either passed its limit, the deadline or a cancel ended it.
type output struct {
	exit      int
	stdout    []byte
	stderr    []byte
	overflow  bool
	timedOut  bool
	cancelled bool
	startErr  bool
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
func (e *Engine) exec(ctx context.Context, req speed.Request, args []string) output {
	rctx, cancel := req.Clock.WithTimeout(ctx, e.tm.deadline)
	defer cancel()
	cmd := exec.Command(e.deps.Install.Path, args...) // #nosec G204 -- the pinned, hash-checked program; fixed argv, no shell
	cmd.Env = env(e.deps.Home, e.deps.TmpDir)
	cmd.Dir = e.deps.Home
	out, errb := &boundedBuf{max: stdoutMax}, &boundedBuf{max: stderrMax}
	cmd.Stdout, cmd.Stderr = out, errb // a nil Stdin reads the null device
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.WaitDelay = e.tm.grace // a child holding the pipes cannot hold Wait
	e.log("ookla_start")
	if err := cmd.Start(); err != nil {
		e.log("ookla_start_failed") // EPERM under a filter that refuses fork and execve
		return output{exit: -1, startErr: true}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-rctx.Done():
		pg := -cmd.Process.Pid
		_ = syscall.Kill(pg, syscall.SIGTERM)
		t, stop := req.Clock.WithTimeout(context.Background(), e.tm.grace)
		select {
		case err = <-done:
		case <-t.Done():
			_ = syscall.Kill(pg, syscall.SIGKILL)
			err = <-done
		}
		stop()
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // nothing of the group outlives a run
	o := output{exit: exitCode(err), stdout: out.b, stderr: errb.b, overflow: out.over || errb.over}
	o.cancelled = ctx.Err() != nil
	o.timedOut = !o.cancelled && rctx.Err() != nil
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
