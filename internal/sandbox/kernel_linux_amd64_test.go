package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"

	"nmb/internal/testbed/host"
)

// taskStatusGlob: the status files of this process's own threads (the child's, never another
// process's): the only place the kernel shows Seccomp and NoNewPrivs per thread (brief 4.4, A3-R08).
const taskStatusGlob = "/proc/self/task/*/status"

// A3-R08: on the PC's real kernel, install a filter that denies only ptrace, from a process
// that already has several threads; ptrace from two other threads gets EPERM and every task
// shows Seccomp 2 and NoNewPrivs 1. Runs in a child process: a filter cannot be removed.
func TestRealKernel(t *testing.T) {
	res := host.ReExec(t, "seccomp-child", child)
	if res.Err != nil || res.ExitCode != 0 || !strings.Contains(string(res.Stdout), "child ok") {
		t.Fatalf("child: rc %d %v\n%s\n%s", res.ExitCode, res.Err, res.Stdout, res.Stderr)
	}
	t.Logf("%s", res.Stdout)
}

func child(t testing.TB) {
	var allow []uint32
	for nr := uint32(0); nr < 512; nr++ {
		if nr != syscall.SYS_PTRACE {
			allow = append(allow, nr)
		}
	}
	ready, done := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]syscall.Errno, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			runtime.LockOSThread() // its own thread, created before install
			ready <- struct{}{}
			<-done
			_, _, errs[i] = syscall.RawSyscall(syscall.SYS_PTRACE, 0xffff, 0, 0)
		}(i)
	}
	<-ready
	<-ready
	if s := install(realKernel{}, auditArch, allow); s != Installed {
		t.Fatalf("install: %s", s)
	}
	close(done)
	wg.Wait()
	for i, e := range errs {
		if e != syscall.EPERM {
			t.Fatalf("thread %d: ptrace gave %v, want EPERM", i, e)
		}
	}
	n, err := checkTasks()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("child ok: %d tasks with Seccomp 2 and NoNewPrivs 1, ptrace EPERM on two threads\n", n)
}

func checkTasks() (int, error) {
	tasks, err := filepath.Glob(taskStatusGlob)
	if err != nil || len(tasks) < 3 {
		return 0, fmt.Errorf("tasks: %d %v", len(tasks), err)
	}
	for _, p := range tasks {
		b, err := os.ReadFile(filepath.Clean(p)) // #nosec G304 -- a status file of this process's own threads
		if err != nil {
			return 0, err
		}
		s := string(b)
		if !strings.Contains(s, "\nSeccomp:\t2\n") || !strings.Contains(s, "\nNoNewPrivs:\t1\n") {
			return 0, fmt.Errorf("%s:\n%s", p, s)
		}
	}
	return len(tasks), nil
}
