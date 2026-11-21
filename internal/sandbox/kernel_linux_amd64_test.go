package sandbox

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"unsafe"

	"nmb/internal/testbed/host"
)

const (
	sysClone3   = 435 // amd64, missing from Go's frozen syscall package
	cloneNewUse = syscall.CLONE_NEWUSER | uintptr(syscall.SIGCHLD)
	// lastNr is above every amd64 number the test needs.
	lastNr = 511
)

// A3-R08, M2, M3: on the PC's real kernel, install a filter from a process that already has
// several threads. ptrace (in the table, not allowed) gets EPERM from two other threads, which
// shows the filter on threads that existed before (TSYNC); getppid (left out of the table)
// gets ENOSYS; clone3 gets ENOSYS; clone with CLONE_NEWUSER and clone without CLONE_THREAD
// (a fork) get EPERM while the runtime still makes new threads. Runs in a child process: a
// filter cannot be removed.
func TestRealKernel(t *testing.T) {
	res := host.ReExec(t, "seccomp-child", child)
	if res.Err != nil || res.ExitCode != 0 || !strings.Contains(string(res.Stdout), "child ok") {
		t.Fatalf("child: rc %d %v\n%s\n%s", res.ExitCode, res.Err, res.Stdout, res.Stderr)
	}
	t.Logf("%s", res.Stdout)
}

// childSpec allows every amd64 number but ptrace, execve, getppid and clone3; getppid is left out of
// the table too, clone3 is answered ENOSYS, clone has the router's rule (flags are the first
// argument on amd64 as on o32), and unshare and socket have the router's rules of RT-1043b2
// (exactly CLONE_FS; the domain AF_UNIX), which decide for their calls before the allow list.
func childSpec() spec {
	s := spec{
		arch: auditArch,
		rules: []flagRule{{nr: syscall.SYS_CLONE, arg: 0, deny: cloneNewMask, need: cloneThread},
			exactRule(syscall.SYS_UNSHARE, 0, syscall.CLONE_FS), exactRule(syscall.SYS_SOCKET, 0, syscall.AF_UNIX),
			exactRule(amd64Getrandom, 2, 0)}, // RT-1043b2a: the router's rule, flags are the third argument here too
		noSys: []uint32{sysClone3},
		known: []numRange{{0, syscall.SYS_GETPPID - 1}, {syscall.SYS_GETPPID + 1, lastNr}},
	}
	for nr := uint32(0); nr <= lastNr; nr++ {
		if nr != syscall.SYS_PTRACE && nr != syscall.SYS_EXECVE && nr != syscall.SYS_GETPPID && nr != sysClone3 && nr != syscall.SYS_CLONE {
			s.allow = append(s.allow, nr)
		}
	}
	return s
}

func child(t testing.TB) {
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
	// The self-check of Proof.Check on a real kernel (RT-1043b1): refused before the filter
	// is on, passed after it, for the proof Require makes from this very install.
	if err := (Proof{state: Installed}).Check(); err == nil {
		t.Fatal("Check passes in a process without a filter")
	}
	s := install(realKernel{}, childSpec())
	if s != Installed {
		t.Fatalf("install: %s", s)
	}
	proof, err := Require(Outcome{state: s})
	if err != nil || proof.Check() != nil {
		t.Fatalf("after a real install: Require %v, Check %v", err, proof.Check())
	}
	close(done)
	wg.Wait()
	for i, e := range errs {
		if e != syscall.EPERM {
			t.Fatalf("thread %d: ptrace gave %v, want EPERM", i, e)
		}
	}
	if _, _, e := syscall.RawSyscall(syscall.SYS_GETPPID, 0, 0, 0); e != syscall.ENOSYS {
		t.Fatalf("getppid (outside the table) gave %v, want ENOSYS", e)
	}
	if _, _, e := syscall.RawSyscall(sysClone3, 0, 0, 0); e != syscall.ENOSYS {
		t.Fatalf("clone3 gave %v, want ENOSYS", e)
	}
	denyProcessClone(t, "CLONE_NEWUSER", cloneNewUse)
	denyProcessClone(t, "SIGCHLD alone, a fork", uintptr(syscall.SIGCHLD))
	statusRules(t)
	getrandomRule(t)
	fmt.Printf("child ok: self-check refused before and passed after the install, ptrace EPERM on two threads, getppid and clone3 ENOSYS, clone(CLONE_NEWUSER) and clone(SIGCHLD) EPERM, unshare only with CLONE_FS, socket only AF_UNIX, getrandom only with flags 0, %d new threads\n", newThreads(t))
}

// amd64Getrandom is getrandom on amd64 (syscall_64.tbl), missing from Go's syscall package.
const amd64Getrandom = 318

// getrandomRule: the rule of RT-1043b2a on a real kernel. With the filter on, getrandom is
// refused with GRND_NONBLOCK (1), GRND_RANDOM (2), GRND_INSECURE (4) and their sum, and with
// the flags value 0 it fills the buffer.
func getrandomRule(t testing.TB) {
	var buf [8]byte
	ask := func(flags uintptr) (uintptr, syscall.Errno) {
		n, _, e := syscall.Syscall(amd64Getrandom, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), flags) // #nosec G103 -- getrandom(2) takes a pointer to the buffer it fills
		return n, e
	}
	for _, flags := range []uintptr{1, 2, 4, 7} {
		if n, e := ask(flags); e != syscall.EPERM {
			t.Fatalf("getrandom(flags %d) gave %d, %v; want EPERM", flags, n, e)
		}
	}
	if n, e := ask(0); e != 0 || n != uintptr(len(buf)) {
		t.Fatalf("getrandom(flags 0) gave %d, %v; want %d bytes", n, e, len(buf))
	}
}

// statusRules: B-R15 on a real kernel (RT-1043b2, brief RT-1043b 5.4). With the filter on,
// unshare is refused with a namespace flag (an unfiltered kernel gives a new user namespace to
// any user), with a namespace flag beside CLONE_FS, with another sharing flag and with no
// flag; unshare(CLONE_FS) works. socket is refused for the network domains and for netlink
// and works for AF_UNIX. The allowed unshare runs on a thread that is not given back.
func statusRules(t testing.TB) {
	for name, flags := range map[string]uintptr{"CLONE_NEWUSER": syscall.CLONE_NEWUSER, "CLONE_NEWNET": syscall.CLONE_NEWNET,
		"CLONE_NEWNS": syscall.CLONE_NEWNS, "CLONE_FS|CLONE_NEWUSER": syscall.CLONE_FS | syscall.CLONE_NEWUSER,
		"CLONE_FS|CLONE_FILES": syscall.CLONE_FS | syscall.CLONE_FILES, "no flag": 0} {
		if _, _, e := syscall.RawSyscall(syscall.SYS_UNSHARE, flags, 0, 0); e != syscall.EPERM {
			t.Fatalf("unshare(%s) gave %v, want EPERM", name, e)
		}
	}
	done := make(chan syscall.Errno, 1)
	go func() {
		runtime.LockOSThread() // not unlocked: the thread with its own file-system state ends here
		_, _, e := syscall.RawSyscall(syscall.SYS_UNSHARE, syscall.CLONE_FS, 0, 0)
		done <- e
	}()
	if e := <-done; e != 0 {
		t.Fatalf("unshare(CLONE_FS) gave %v, want success", e)
	}
	for name, domain := range map[string]int{"AF_INET": syscall.AF_INET, "AF_INET6": syscall.AF_INET6, "AF_NETLINK": syscall.AF_NETLINK,
		"AF_PACKET": syscall.AF_PACKET, "AF_UNSPEC": syscall.AF_UNSPEC} {
		for _, typ := range []int{syscall.SOCK_STREAM, syscall.SOCK_DGRAM, syscall.SOCK_RAW} {
			if fd, err := syscall.Socket(domain, typ, 0); err != syscall.EPERM {
				t.Fatalf("socket(%s, type %d) gave %d, %v; want EPERM", name, typ, fd, err)
			}
		}
	}
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("socket(AF_UNIX) gave %v, want a socket", err)
	}
	_ = syscall.Close(fd)
}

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
