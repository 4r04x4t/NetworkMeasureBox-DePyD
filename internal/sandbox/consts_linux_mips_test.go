package sandbox

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

const sysnumFile = "sysnum_linux_mips.txt"

// sysnumTable reads the committed o32 table (name to number).
func sysnumTable(t *testing.T) map[string]uint32 {
	t.Helper()
	f, err := os.Open(sysnumFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tbl := map[string]uint32{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if a, b, ok := strings.Cut(sc.Text(), "\t"); ok && !strings.HasPrefix(a, "#") {
			n, err := strconv.ParseUint(b, 10, 32)
			if err != nil {
				t.Fatal(err)
			}
			tbl[a] = uint32(n)
		}
	}
	return tbl
}

// A3-R09: the o32 constants: Go's own SYS_PRCTL, the kernel table, AUDIT_ARCH_MIPS.
func TestMipsConstants(t *testing.T) {
	if syscall.SYS_PRCTL != 4192 || prSetNoNewPrivs != 38 {
		t.Fatalf("prctl %d", syscall.SYS_PRCTL)
	}
	if sysSeccomp != 4352 || auditArch != 8 {
		t.Fatalf("seccomp %d arch %d", sysSeccomp, auditArch)
	}
	tbl := sysnumTable(t)
	want := map[string]uint32{"seccomp": sysSeccomp, "prctl": syscall.SYS_PRCTL, "read": syscall.SYS_READ,
		"write": syscall.SYS_WRITE, "ptrace": syscall.SYS_PTRACE, "execve": syscall.SYS_EXECVE,
		"exit_group": syscall.SYS_EXIT_GROUP, "clone": syscall.SYS_CLONE, "clone3": 4435}
	for n, v := range want {
		if tbl[n] != v {
			t.Errorf("%s: table %d, want %d", n, tbl[n], v)
		}
	}
}

// neverAllowed: calls of the 5.10 table the router's filter must answer EPERM (brief 4.2 and
// verifier finding M5): no other program, no namespace, no module, no tracing, no mount,
// no change of owner or mode by path, no new filter.
// RT-1043b1 (brief RT-1043b 5.4): fchmod and fchown left this list, because internal/statefile
// sets mode and owner on the descriptor of every file it writes; uid 372 has neither CAP_CHOWN
// nor CAP_FOWNER, so they change nothing but its own files. The path forms stay here.
// RT-1043b1 makes no socket at all (B-R14): the whole socket family and fchdir are refused
// until RT-1043b2 allows what the status socket needs, with argument rules.
var neverAllowed = []string{
	"bpf", "setns", "unshare", "ptrace", "mount", "umount2", "pivot_root", "chroot",
	"init_module", "finit_module", "delete_module", "kexec_load", "execve", "execveat",
	"process_vm_readv", "process_vm_writev", "perf_event_open", "userfaultfd",
	"keyctl", "add_key", "request_key", "swapon", "swapoff", "reboot", "open_by_handle_at",
	"setuid", "setgid", "setreuid", "setregid", "setresuid", "setresgid", "setgroups",
	"chmod", "fchmodat", "chown", "lchown", "fchownat",
	"seccomp", "fork", "syscall",
	"socket", "socketpair", "bind", "connect", "listen", "accept", "accept4", "sendto", "recvfrom",
	"sendmsg", "recvmsg", "getsockopt", "setsockopt", "getsockname", "getpeername", "shutdown",
	"fchdir", "chdir", "adjtimex", "rename", "unlink", "truncate", "ftruncate",
	// The o32 multiplexers (verifier finding 7 of RT-1043b1): one number that reaches a whole
	// family whatever the list says about the family's own numbers. socketcall (4102) is every
	// socket call, ipc (4117) every System V IPC call, syscall (4000, above) any call at all;
	// io_uring does I/O through shared rings no filter sees.
	"socketcall", "ipc", "io_uring_setup", "io_uring_enter", "io_uring_register",
}

// The multiplexers by number: the table could be wrong about a name.
var multiplexerNumbers = map[string]uint32{"syscall": 4000, "socketcall": 4102, "ipc": 4117,
	"io_uring_setup": 4425, "io_uring_enter": 4426, "io_uring_register": 4427}

// Finding 7: the multiplexers are in the table under their o32 numbers and are answered EPERM.
func TestMipsMultiplexersRefused(t *testing.T) {
	tbl := sysnumTable(t)
	prog, err := build(filterSpec())
	if err != nil {
		t.Fatal(err)
	}
	for name, nr := range multiplexerNumbers {
		if tbl[name] != nr {
			t.Errorf("%s: table %d, want %d", name, tbl[name], nr)
		}
		for _, arg0 := range []uint64{0, 1, 4183} { // any first argument: a sub-call number, a call number
			if got := run(t, prog, call{arch: auditArch, nr: nr, args: [seccompArgs]uint64{arg0}}); got != retEPERM {
				t.Errorf("%s (%d) with first argument %d: %#x, want EPERM", name, nr, arg0, got)
			}
		}
	}
}

// statefileCalls: what RT-1043b1 added to the allow list, all on descriptors of the checked run
// folder (allow_linux_mips.txt names the caller of each).
var statefileCalls = []string{"fchmod", "fchown", "flock", "fsync", "getdents64", "getrandom", "renameat", "unlinkat"}

// B-R15: the calls the router daemon's file writes need are allowed, and the allow list of
// traced calls is exactly these: a name added to the list without this review fails here.
func TestMipsStatefileCallsAllowed(t *testing.T) {
	tbl := sysnumTable(t)
	prog, err := build(filterSpec())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range statefileCalls {
		nr, ok := tbl[name]
		if !ok {
			t.Fatalf("%s is not in %s", name, sysnumFile)
		}
		if got := run(t, prog, call{arch: auditArch, nr: nr}); got != seccompRetAllow {
			t.Errorf("%s (%d): %#x, want allow", name, nr, got)
		}
	}
	data, err := os.ReadFile("allow_linux_mips.txt")
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, line := range strings.Split(string(data), "\n") {
		if line != "" && !strings.HasPrefix(line, "#") {
			listed = append(listed, line)
		}
	}
	if strings.Join(listed, " ") != strings.Join(statefileCalls, " ") {
		t.Fatalf("allow_linux_mips.txt lists %v, reviewed here: %v", listed, statefileCalls)
	}
}

// The filter of the router build, run over the calls: M5 (never allowed, EPERM), M3 (clone3
// ENOSYS, clone only without a namespace flag), M2 (a number outside the table ENOSYS), and
// the runtime's basics allowed.
func TestMipsFilter(t *testing.T) {
	tbl := sysnumTable(t)
	prog, err := build(filterSpec())
	if err != nil {
		t.Fatal(err)
	}
	answer := func(nr uint32, arg0 uint64) uint32 {
		return run(t, prog, call{arch: auditArch, nr: nr, args: [seccompArgs]uint64{arg0}})
	}
	for _, name := range neverAllowed {
		nr, ok := tbl[name]
		if !ok {
			t.Errorf("%s is not in %s", name, sysnumFile)
			continue
		}
		if got := answer(nr, 0); got != retEPERM {
			t.Errorf("%s (%d): %#x, want EPERM", name, nr, got)
		}
	}
	if got := answer(tbl["clone3"], 0); got != retENOSYS {
		t.Errorf("clone3: %#x, want ENOSYS", got)
	}
	// 4441 is epoll_pwait2 (5.11), which the 5.10 table lacks; the go1.27.4 runtime issues
	// epoll_pwait (4313) only. 4017 and 4369 are holes.
	for _, nr := range []uint32{4441, 4442, 4017, 4369, 0, 3999, 5000, 0xffffffff} {
		if _, ok := tbl["epoll_pwait2"]; ok {
			t.Fatal("the table has epoll_pwait2: not the 5.10 table")
		}
		if got := answer(nr, 0); got != retENOSYS {
			t.Errorf("number %d outside the table: %#x, want ENOSYS", nr, got)
		}
	}
	for _, name := range []string{"mmap", "futex", "kill", "tgkill", "rt_sigreturn", "exit_group", "write"} {
		if got := answer(tbl[name], 0); got != seccompRetAllow {
			t.Errorf("%s: %#x, want allow", name, got)
		}
	}
	if got := answer(syscall.SYS_CLONE, goThreadFlags); got != seccompRetAllow {
		t.Errorf("clone as the runtime calls it: %#x", got)
	}
	for _, f := range []uint64{syscall.CLONE_NEWNS, syscall.CLONE_NEWUSER, syscall.CLONE_NEWPID, syscall.CLONE_NEWNET,
		syscall.CLONE_NEWUTS, syscall.CLONE_NEWIPC, syscall.CLONE_NEWCGROUP, syscall.CLONE_NEWTIME} {
		if got := answer(syscall.SYS_CLONE, f|goThreadFlags); got != retEPERM {
			t.Errorf("clone with flag %#x: %#x, want EPERM", f, got)
		}
	}
}

// Finding 3 of the second round, on the router's own filter: clone makes a thread or nothing.
// A fork, a bare clone and the clone of syscall.doCheckClonePidfd (VFORK, VM, PIDFD) get
// EPERM; the runtime's thread flags pass.
func TestMipsCloneNeedsThread(t *testing.T) {
	prog, err := build(filterSpec())
	if err != nil {
		t.Fatal(err)
	}
	clone := func(flags uint64) uint32 {
		return run(t, prog, call{arch: auditArch, nr: syscall.SYS_CLONE, args: [seccompArgs]uint64{flags}})
	}
	for _, f := range []uint64{uint64(syscall.SIGCHLD), 0, syscall.CLONE_VFORK | syscall.CLONE_VM | syscall.CLONE_PIDFD,
		goThreadFlags &^ syscall.CLONE_THREAD} {
		if got := clone(f); got != retEPERM {
			t.Errorf("clone(%#x) without CLONE_THREAD: %#x, want EPERM", f, got)
		}
	}
	if got := clone(goThreadFlags); got != seccompRetAllow {
		t.Errorf("clone as the runtime calls it: %#x", got)
	}
}

// Every allowed number and every ENOSYS number is one the table has, and the ranges are the table.
func TestMipsListsInTable(t *testing.T) {
	have := map[uint32]bool{}
	for _, nr := range sysnumTable(t) {
		have[nr] = true
	}
	s := filterSpec()
	for _, nr := range append(append([]uint32{}, s.allow...), s.noSys...) {
		if !have[nr] {
			t.Errorf("%d is not in the table", nr)
		}
	}
	n := 0
	for _, r := range s.known {
		for nr := r.lo; nr <= r.hi; nr++ {
			n++
			if !have[nr] {
				t.Errorf("range %d-%d holds %d, which the table lacks", r.lo, r.hi, nr)
			}
		}
	}
	if n != len(have) {
		t.Errorf("ranges hold %d numbers, the table %d", n, len(have))
	}
}

// RT-1043b1, second check finding 1: the call of Proof.Check's self-check (execve) gets the
// answer Check expects from the router's own generated program, whatever its arguments.
func TestMipsSelfCheckCallRefused(t *testing.T) {
	prog := mustBuild(t, filterSpec())
	for _, arg0 := range []uint64{0, 1, 0xffffffff} {
		got := run(t, prog, call{arch: auditArch, nr: syscall.SYS_EXECVE, args: [seccompArgs]uint64{arg0}})
		if got != seccompRetErrno|uint32(selfCheckAnswer) {
			t.Errorf("execve(%#x): %#x, want the errno the self-check expects", arg0, got)
		}
	}
}
