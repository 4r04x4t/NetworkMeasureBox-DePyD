package netns

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/tier"
)

// maxOutput caps what is kept of a child's output.
const maxOutput = 4 << 20

// bedResult is how the bed's child process ended.
type bedResult struct {
	out     []byte
	exit    int
	err     error
	notRun  notRun
	feature string
}

// childArgs re-run exactly this test, verbosely, so the parent can read the child's result.
func childArgs(test string) []string {
	return []string{"-test.run=^" + regexp.QuoteMeta(test) + "$", "-test.count=1", "-test.v"}
}

// childEnv is the environment without the test bed's own markers, plus the given entries.
func childEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == envMarker || k == envRole {
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

// withEnv replaces or adds one entry.
func withEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k != key {
			out = append(out, kv)
		}
	}
	return append(out, key+"="+value)
}

// bedCloneflags are the bed's own namespaces: user, network and mount (5.4.1 point 1), and a PID
// namespace whose init the bed is. When the bed's process ends, however it ends (its test's end,
// a crash, or its Pdeathsig SIGKILL when the test process is killed or times out), the kernel
// kills every process left in that PID namespace (pid_namespaces(7)), so nothing the bed started
// outlives it and its namespaces go with it (5.4.7). A Users bed's second execve clears that
// Pdeathsig (its capabilities grow), so it sets it again at once (keepParentDeath, stage 2).
const bedCloneflags = unix.CLONE_NEWUSER | unix.CLONE_NEWNET | unix.CLONE_NEWNS | unix.CLONE_NEWPID

// startBed starts the bed's child: the test binary re-executed with bedCloneflags. One user: Go
// writes the map 0 -> the caller before the child's execve. Users: the child starts unmapped and
// blocked; the parent writes its maps with newuidmap and newgidmap and then releases it (5.4.1
// point 1). The child is started and waited for on one locked thread, because its Pdeathsig
// belongs to the thread that started it (prctl(2)).
func startBed(t testing.TB, m marker, plan usersPlan) bedResult {
	exe, err := os.Executable()
	if err != nil {
		return bedResult{err: fmt.Errorf("netns: finding the test binary: %w", err)}
	}
	m.Tmp = filepath.Join(t.TempDir(), "c")
	if err := os.Mkdir(m.Tmp, 0o700); err != nil {
		return bedResult{err: fmt.Errorf("netns: %w", err)}
	}
	cmd := exec.Command(exe, childArgs(m.Test)...) // #nosec G204 -- the test binary itself with fixed test flags
	cmd.Env = withEnv(childEnv(envMarker+"="+m.encode()), envTmpdir, m.Tmp)
	out := &capped{}
	cmd.Stdout, cmd.Stderr = out, out
	attr := &syscall.SysProcAttr{Cloneflags: bedCloneflags, Pdeathsig: syscall.SIGKILL}
	cmd.SysProcAttr = attr
	if !m.Users {
		attr.UidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: int(m.UID), Size: 1}}
		attr.GidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: int(m.GID), Size: 1}}
	}
	return onLockedThread(func() bedResult {
		if !m.Users {
			return finish(cmd, out, cmd.Start())
		}
		return startUsers(cmd, out, m, plan)
	})
}

// onLockedThread runs fn on a goroutine locked to its thread for the whole call.
func onLockedThread(fn func() bedResult) bedResult {
	done := make(chan bedResult, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		done <- fn()
	}()
	return <-done
}

func startUsers(cmd *exec.Cmd, out *capped, m marker, plan usersPlan) bedResult {
	r, w, err := os.Pipe()
	if err != nil {
		return bedResult{err: fmt.Errorf("netns: %w", err)}
	}
	cmd.ExtraFiles = []*os.File{r}
	err = cmd.Start()
	_ = r.Close()
	defer func() { _ = w.Close() }()
	if err != nil {
		return finish(cmd, out, err)
	}
	nr, err := plan.writeMaps(cmd.Process.Pid, m.UID, m.GID)
	if nr.Reason != "" || err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return bedResult{out: out.bytes(), notRun: nr, feature: "users", err: err}
	}
	if _, err := w.Write([]byte("g")); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return bedResult{out: out.bytes(), err: fmt.Errorf("netns: releasing the child: %w", err)}
	}
	return finish(cmd, out, nil)
}

// finish waits for a started child, or classifies the start error.
func finish(cmd *exec.Cmd, out *capped, startErr error) bedResult {
	if startErr != nil {
		if errno, ok := cloneRefused(startErr); ok {
			return bedResult{notRun: notRun{Reason: tier.ReasonUserNSRefused, Detail: errno.Error()}, feature: "-"}
		}
		return bedResult{err: fmt.Errorf("netns: starting the bed: %w", startErr)}
	}
	err := cmd.Wait()
	res := bedResult{out: out.bytes(), exit: cmd.ProcessState.ExitCode()}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		res.err = err
	}
	return res
}

// capped keeps at most maxOutput bytes.
type capped struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *capped) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := maxOutput - c.buf.Len(); room > 0 {
		c.buf.Write(b[:min(len(b), room)])
	}
	return len(b), nil
}

func (c *capped) bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.buf.Bytes())
}
