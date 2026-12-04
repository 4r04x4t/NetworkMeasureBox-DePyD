//go:build !router

package oonisvc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"nmb/internal/clock"
)

// killGrace is how long the program has after SIGTERM before SIGKILL.
const killGrace = 10 * time.Second

// ExecStarter starts the program through its open file (/proc/self/fd/N: the inode that was
// hashed, not a name that could be swapped), no shell, the argument list as given, a fixed
// environment (HOME is its home: the box's own resolver, no proxy from the environment), stdin
// and stdout to the null device, its own process group; on ctx's end the group gets SIGTERM,
// then SIGKILL after killGrace, and nothing of the group outlives a run.
func ExecStarter(home string, clk clock.Clock) Starter {
	return func(ctx context.Context, prog *os.File, args []string) int {
		path := "/proc/self/fd/" + strconv.Itoa(int(prog.Fd())) // #nosec G115 -- a small descriptor
		cmd := exec.Command(path, args...)                      // #nosec G204 -- the pinned, hash-checked open file; checked arguments, no shell
		cmd.Env = []string{"HOME=" + home, "LANG=C", "TMPDIR=" + home}
		cmd.Dir = home
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
		cmd.WaitDelay = killGrace
		if err := cmd.Start(); err != nil {
			return -1
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		var err error
		select {
		case err = <-done:
		case <-ctx.Done():
			pg := -cmd.Process.Pid
			_ = syscall.Kill(pg, syscall.SIGTERM)
			t, stop := clk.WithTimeout(context.Background(), killGrace)
			select {
			case err = <-done:
			case <-t.Done():
				_ = syscall.Kill(pg, syscall.SIGKILL)
				err = <-done
			}
			stop()
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return exitCode(err)
	}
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
