//go:build amd64 || arm64 || arm

package sandbox

import (
	"runtime"
	"syscall"
	"testing"
)

// Helpers of the tests that install a filter on a real kernel (kernel_linux_amd64_test.go,
// kernel_general_linux_test.go). clone takes its flags as the first argument on the three
// architectures (kernel/fork.c: x86-64's order, and CONFIG_CLONE_BACKWARDS on arm and arm64).

// denyProcessClone asks for a child process: in a new user namespace, or a plain fork. An
// unfiltered kernel gives both to any user. If the filter lets it through, the new process
// leaves at once.
func denyProcessClone(t testing.TB, what string, flags uintptr) {
	pid, _, e := syscall.RawSyscall(syscall.SYS_CLONE, flags, 0, 0)
	if e == 0 && pid == 0 {
		_, _, _ = syscall.RawSyscall(syscall.SYS_EXIT_GROUP, 0, 0, 0) // the unwanted child
	}
	if e == 0 {
		_, _ = syscall.Wait4(int(pid), nil, 0, nil)
	}
	if e != syscall.EPERM {
		t.Fatalf("clone(%s) gave pid %d, %v; want EPERM", what, pid, e)
	}
}

// newThreads makes the runtime start threads after the filter is on (its clone carries
// CLONE_THREAD and no namespace flag) and returns how many distinct ones ran.
func newThreads(t testing.TB) int {
	const want = 4
	tids := make(chan int, want)
	hold := make(chan struct{})
	for i := 0; i < want; i++ {
		go func() {
			runtime.LockOSThread()
			tids <- syscall.Gettid()
			<-hold // keep the thread, so the next goroutine needs a new one
		}()
	}
	seen := map[int]bool{}
	for i := 0; i < want; i++ {
		seen[<-tids] = true
	}
	close(hold)
	if len(seen) != want {
		t.Fatalf("%d threads after install, want %d", len(seen), want)
	}
	return len(seen)
}
