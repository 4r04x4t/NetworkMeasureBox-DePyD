//go:build amd64 || arm64 || arm

package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"nmb/internal/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// noSeccompLine is what the child prints where the filter cannot be installed.
const noSeccompLine = "general child: no seccomp here"

// Package P-10a-1, on a real kernel: the general build's own filter (Install(On), the generated
// list of this architecture) is installed in a child process, once with GOMAXPROCS 1 and once
// with 4. Under it the Go runtime must go on working (new threads, garbage collections with
// memory given back, timers, the poller, signals delivered and handled, preemption), the
// calls the filter must refuse get EPERM (or ENOSYS for clone3 and for a number outside the
// table), and the child ends by itself with code 0: nothing was killed.
//
// Where the kernel or the emulator has no seccomp for this architecture (QEMU user mode
// answers ENOSYS) the test is recorded as not run; on amd64, which the gate runs on real
// kernels only, that is a failure.
func TestGeneralFilterOnTheKernel(t *testing.T) {
	if raceOn {
		// The race detector's runtime makes system calls of its own that the filter refuses; they
		// are not the product's (CGO_ENABLED=0, no -race), so the child would test the build.
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonNotProductBuild, "race detector: its own system calls are not the product's")
	}
	for _, procs := range []string{"1", "4"} {
		res := host.ReExec(t, "general-filter-"+procs, generalChild, host.WithEnv("GOMAXPROCS="+procs))
		if host.InChild() {
			continue
		}
		out := string(res.Stdout)
		if strings.Contains(out, noSeccompLine) {
			if runtime.GOARCH == "amd64" {
				t.Fatalf("GOMAXPROCS %s: the filter could not be installed on amd64:\n%s", procs, out)
			}
			tier.NotRun(t, tier.TierUnit, "", tier.ReasonModuleNotLoaded,
				"no seccomp for "+runtime.GOARCH+" on this kernel or emulator (QEMU user mode has none)")
		}
		if res.Err != nil || res.ExitCode != 0 || !strings.Contains(out, "general child ok") {
			t.Fatalf("GOMAXPROCS %s: child rc %d %v\n%s\n%s", procs, res.ExitCode, res.Err, res.Stdout, res.Stderr)
		}
		t.Logf("GOMAXPROCS %s: %s", procs, strings.TrimSpace(out))
	}
}

func generalChild(t testing.TB) {
	// threads that exist before the install: TSYNC must put the filter on them too
	ready, done := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	early := make([]syscall.Errno, 2)
	for i := range early {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			runtime.LockOSThread()
			ready <- struct{}{}
			<-done
			_, _, early[i] = syscall.RawSyscall(syscall.SYS_PTRACE, 0 /* PTRACE_TRACEME */, 0, 0)
		}(i)
	}
	<-ready
	<-ready
	out := Install(On)
	if out.State() == Unsupported {
		fmt.Printf("%s (state %s)\n", noSeccompLine, out.State())
		close(done)
		wg.Wait()
		return
	}
	proof, err := Require(out)
	if err != nil || proof.Check() != nil {
		t.Fatalf("Install(On): state %s, Require %v, Check %v", out.State(), err, proof.Check())
	}
	close(done)
	wg.Wait()
	for i, e := range early {
		if e != syscall.EPERM {
			t.Fatalf("thread %d made before the install: ptrace gave %v, want EPERM", i, e)
		}
	}
	threads := newThreads(t)
	gcs := runtimeUnderFilter(t, clock.New(nil, nil))
	refused := refusedOnTheKernel(t)
	fmt.Printf("general child ok: %s, GOMAXPROCS %d, filter installed and self-check passed, %d new threads, %d collections, signal handled, timers and poller ran, %d calls refused\n",
		runtime.GOARCH, runtime.GOMAXPROCS(0), threads, gcs, refused)
}

// underFilterBound is how long each part of the runtime is waited for before the child fails.
const underFilterBound = 10 * time.Second

// runtimeUnderFilter makes the runtime use its own calls with the filter on: heap growth and
// release (mmap, madvise, munmap), collections on several goroutines (futex, the background
// workers' threads), timers (the poller's wait, nanosleep), a signal sent to the process and
// handled (rt_sigaction, rt_sigprocmask, sigaltstack on a new thread, rt_sigreturn),
// preemption of a busy loop (tgkill with SIGURG), and a pipe read through the poller with a
// deadline (epoll_ctl, epoll_pwait, eventfd2's wake-up). The clock is the real one: the calls
// behind real timers are what is tested. It returns how many collections ran.
func runtimeUnderFilter(t testing.TB, clk clock.Clock) uint32 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go churn(&wg)
	}
	wg.Wait()
	runtime.GC()
	debug.FreeOSMemory()
	runtime.ReadMemStats(&after)
	if after.NumGC <= before.NumGC {
		t.Fatalf("no collection ran under the filter (%d before, %d after)", before.NumGC, after.NumGC)
	}
	timersUnderFilter(t, clk)
	signalUnderFilter(t, clk)
	preemptUnderFilter(t, clk)
	pollerUnderFilter(t, clk)
	return after.NumGC - before.NumGC
}

// churn allocates 64 MiB in pieces and keeps a few, so that the heap grows and is collected.
func churn(wg *sync.WaitGroup) {
	defer wg.Done()
	var keep [][]byte
	for i := 0; i < 64; i++ {
		keep = append(keep, make([]byte, 1<<20))
		if len(keep) > 8 {
			keep = keep[4:]
		}
	}
	runtime.KeepAlive(keep)
}

// within waits for done, or fails the child when the bound passes first.
func within(t testing.TB, clk clock.Clock, done <-chan struct{}, what string) {
	bound := clk.NewTimer(underFilterBound)
	defer bound.Stop()
	select {
	case <-done:
	case <-bound.C():
		t.Fatalf("%s under the filter", what)
	}
}

func timersUnderFilter(t testing.TB, clk clock.Clock) {
	fired := make(chan struct{})
	clk.AfterFunc(20*time.Millisecond, func() { close(fired) })
	tick := clk.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for i := 0; i < 5; i++ {
		<-tick.C()
	}
	within(t, clk, fired, "a timer did not fire")
	if err := clk.Sleep(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("sleep under the filter: %v", err)
	}
}

func signalUnderFilter(t testing.TB, clk clock.Clock) {
	got := make(chan os.Signal, 1)
	signal.Notify(got, syscall.SIGUSR1)
	defer signal.Stop(got)
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatalf("kill(self, SIGUSR1): %v", err)
	}
	seen := make(chan struct{})
	go func() { <-got; close(seen) }()
	within(t, clk, seen, "the signal was not delivered")
}

// preemptUnderFilter: a goroutine that never yields must still be preempted (sysmon sends
// SIGURG to its thread with tgkill), or the second goroutine never runs with GOMAXPROCS 1.
func preemptUnderFilter(t testing.TB, clk clock.Clock) {
	stop := make(chan struct{})
	spun := make(chan struct{})
	go spin(stop, spun)
	ran := make(chan struct{})
	go func() { close(ran) }()
	within(t, clk, ran, "a goroutine beside a busy loop never ran")
	close(stop)
	<-spun
}

// spin is a loop without a call the scheduler could switch at; it looks at stop now and then.
func spin(stop <-chan struct{}, spun chan<- struct{}) {
	defer close(spun)
	for n := 1; ; n++ {
		if n&0xffffff != 0 {
			continue
		}
		select {
		case <-stop:
			return
		default:
		}
	}
}

func pollerUnderFilter(t testing.TB, clk clock.Clock) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()
	if err := r.SetReadDeadline(clk.Wall().Add(30 * time.Millisecond)); err != nil {
		t.Fatalf("deadline on a pipe: %v", err)
	}
	buf := make([]byte, 1)
	if _, err := r.Read(buf); !os.IsTimeout(err) {
		t.Fatalf("read with a deadline gave %v, want a timeout", err)
	}
	go func() { _, _ = w.Write([]byte{1}) }()
	_ = r.SetReadDeadline(clk.Wall().Add(underFilterBound))
	if n, err := r.Read(buf); n != 1 || err != nil {
		t.Fatalf("read through the poller: %d, %v", n, err)
	}
}

// refusedOnTheKernel issues the calls the filter must refuse and returns how many it tried.
// Every one of them succeeds for an ordinary user in a process without the filter, unless
// its line says otherwise: so EPERM here is the filter's answer, not the kernel's own.
func refusedOnTheKernel(t testing.TB) int {
	n := 0
	want := func(what string, e, expect syscall.Errno) {
		n++
		if e != expect {
			t.Fatalf("%s gave %v (%d), want %v", what, e, int(e), expect)
		}
	}
	raw := func(nr, a, b, c uintptr) syscall.Errno {
		_, _, e := syscall.RawSyscall(nr, a, b, c)
		return e
	}
	// another program: execve of a shell that would exit with 97 if it ever ran
	sh, _ := syscall.BytePtrFromString("/bin/sh")
	arg1, _ := syscall.BytePtrFromString("-c")
	arg2, _ := syscall.BytePtrFromString("exit 97")
	argv := []*byte{sh, arg1, arg2, nil}
	want("execve(/bin/sh)", raw(syscall.SYS_EXECVE, uintptr(unsafe.Pointer(sh)), uintptr(unsafe.Pointer(&argv[0])), 0), syscall.EPERM) // #nosec G103 -- execve(2) takes the path and the argument vector
	want("ptrace(PTRACE_TRACEME)", raw(syscall.SYS_PTRACE, 0, 0, 0), syscall.EPERM)
	// mount is EPERM for an ordinary user without the filter too; it is here so that a run as
	// root shows the filter's answer
	want("mount", raw(syscall.SYS_MOUNT, 0, 0, 0), syscall.EPERM)
	want("setuid(own uid)", raw(syscall.SYS_SETUID, uintptr(syscall.Getuid()), 0, 0), syscall.EPERM)
	want("chdir(/bin/sh)", raw(syscall.SYS_CHDIR, uintptr(unsafe.Pointer(sh)), 0, 0), syscall.EPERM) // #nosec G103 -- chdir(2) takes a path
	want("unshare(CLONE_NEWUSER)", raw(syscall.SYS_UNSHARE, syscall.CLONE_NEWUSER, 0, 0), syscall.EPERM)
	want("unshare(CLONE_NEWNET)", raw(syscall.SYS_UNSHARE, syscall.CLONE_NEWNET, 0, 0), syscall.EPERM)
	want("seccomp, a second filter", raw(sysSeccomp, seccompSetModeFilter, 0, 0), syscall.EPERM)
	want("clone3", raw(clone3Nr, 0, 0, 0), syscall.ENOSYS)
	want("a number outside the table", raw(500, 0, 0, 0), syscall.ENOSYS)
	if runtime.GOARCH == "amd64" {
		// getpid with __X32_SYSCALL_BIT: no x32 call passes (a kernel without x32 answers ENOSYS too)
		want("getpid with __X32_SYSCALL_BIT", raw(syscall.SYS_GETPID|x32Bit, 0, 0, 0), syscall.ENOSYS)
	}
	denyProcessClone(t, "CLONE_NEWUSER", syscall.CLONE_NEWUSER|uintptr(syscall.SIGCHLD))
	denyProcessClone(t, "SIGCHLD alone, a fork", uintptr(syscall.SIGCHLD))
	n += 2
	n += refusedSockets(t)
	n += refusedRandom(t)
	return n
}

// clone3Nr is clone3 on the three architectures; Go's frozen syscall package has no name for it.
const clone3Nr = 435

// refusedSockets: no raw, packet or netlink socket but NETLINK_ROUTE, no socket option outside
// the list; the control socket's domain and a TCP socket work.
func refusedSockets(t testing.TB) int {
	n := 0
	for name, s := range map[string][3]int{
		"AF_NETLINK sock_diag": {syscall.AF_NETLINK, syscall.SOCK_RAW, syscall.NETLINK_INET_DIAG},
		"AF_NETLINK audit":     {syscall.AF_NETLINK, syscall.SOCK_RAW, syscall.NETLINK_AUDIT},
		"AF_NETLINK uevent":    {syscall.AF_NETLINK, syscall.SOCK_RAW, syscall.NETLINK_KOBJECT_UEVENT},
		"AF_NETLINK dgram":     {syscall.AF_NETLINK, syscall.SOCK_DGRAM, 0},
		"AF_PACKET":            {syscall.AF_PACKET, syscall.SOCK_DGRAM, 0},
		"AF_INET raw ICMP":     {syscall.AF_INET, syscall.SOCK_RAW, syscall.IPPROTO_ICMP},
		"AF_INET6 raw ICMP":    {syscall.AF_INET6, syscall.SOCK_RAW, syscall.IPPROTO_ICMPV6},
		"AF_INET UDP-Lite":     {syscall.AF_INET, syscall.SOCK_DGRAM, syscall.IPPROTO_UDPLITE},
		"AF_UNSPEC":            {syscall.AF_UNSPEC, syscall.SOCK_STREAM, 0},
		"AF_INET UDP proto":    {syscall.AF_INET, syscall.SOCK_DGRAM | syscall.SOCK_CLOEXEC, syscall.IPPROTO_UDP},
		"AF_INET MPTCP":        {syscall.AF_INET, syscall.SOCK_STREAM, 262},
	} {
		n++
		if fd, err := syscall.Socket(s[0], s[1], s[2]); err != syscall.EPERM {
			t.Fatalf("socket(%s) gave %d, %v; want EPERM", name, fd, err)
		}
	}
	for name, s := range map[string][3]int{
		"AF_UNIX":     {syscall.AF_UNIX, syscall.SOCK_STREAM | syscall.SOCK_CLOEXEC, 0},
		"AF_INET TCP": {syscall.AF_INET, syscall.SOCK_STREAM | syscall.SOCK_CLOEXEC, 0},
	} {
		n++
		allowedSocket(t, name, s)
	}
	// the probe's socket: the filter lets it through; whether the kernel gives one depends on
	// net.ipv4.ping_group_range (EACCES when the group is outside it), never EPERM
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, syscall.IPPROTO_ICMP)
	if err == syscall.EPERM {
		t.Fatalf("socket(AF_INET, SOCK_DGRAM, IPPROTO_ICMP) gave EPERM: the filter refused the probe's socket")
	}
	if err == nil {
		_ = syscall.Close(fd)
	}
	return n
}

// allowedSocket: the socket is made; SO_LINGER, which is not in the list (an ordinary user may
// set it without the filter), is refused on it; SO_RCVBUF, which is, works.
func allowedSocket(t testing.TB, name string, s [3]int) {
	fd, err := syscall.Socket(s[0], s[1], s[2])
	if err != nil {
		t.Fatalf("socket(%s) gave %v, want a socket", name, err)
	}
	defer func() { _ = syscall.Close(fd) }()
	if err := syscall.SetsockoptLinger(fd, syscall.SOL_SOCKET, syscall.SO_LINGER, &syscall.Linger{}); err != syscall.EPERM {
		t.Fatalf("setsockopt(%s, SO_LINGER) gave %v, want EPERM", name, err)
	}
	if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_RCVBUF, 65536); err != nil {
		t.Fatalf("setsockopt(%s, SO_RCVBUF) gave %v, want success", name, err)
	}
}

// refusedRandom: getrandom only with the flags value 0.
func refusedRandom(t testing.TB) int {
	var buf [8]byte
	ask := func(flags uintptr) (uintptr, syscall.Errno) {
		n, _, e := syscall.Syscall(sysGetrandom, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), flags) // #nosec G103 -- getrandom(2) takes a pointer to the buffer it fills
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
	return 4
}
