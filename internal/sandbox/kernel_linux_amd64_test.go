package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
)

const childEnv = "NMB_SANDBOX_CHILD"

// TestMain runs the child half of TestRealKernel when the environment asks for it.
func TestMain(m *testing.M) {
	if os.Getenv(childEnv) == "1" {
		os.Exit(child())
	}
	os.Exit(m.Run())
}

// A3-R08: on the PC's real kernel, install a filter that denies only ptrace, from a process
// that already has several threads; ptrace from two other threads gets EPERM and every task
// shows Seccomp 2 and NoNewPrivs 1. Runs in a child process: a filter cannot be removed.
func TestRealKernel(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), childEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "child ok") {
		t.Fatalf("child: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

func child() int {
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
		fmt.Println("install:", s)
		return 1
	}
	close(done)
	wg.Wait()
	for i, e := range errs {
		if e != syscall.EPERM {
			fmt.Printf("thread %d: ptrace gave %v, want EPERM\n", i, e)
			return 1
		}
	}
	return checkTasks()
}

func checkTasks() int {
	tasks, err := filepath.Glob("/proc/self/task/*/status")
	if err != nil || len(tasks) < 3 {
		fmt.Println("tasks:", len(tasks), err)
		return 1
	}
	for _, p := range tasks {
		b, err := os.ReadFile(p)
		if err != nil {
			fmt.Println(err)
			return 1
		}
		s := string(b)
		if !strings.Contains(s, "\nSeccomp:\t2\n") || !strings.Contains(s, "\nNoNewPrivs:\t1\n") {
			fmt.Printf("%s:\n%s\n", p, s)
			return 1
		}
	}
	fmt.Printf("child ok: %d tasks with Seccomp 2 and NoNewPrivs 1, ptrace EPERM on two threads\n", len(tasks))
	return 0
}
