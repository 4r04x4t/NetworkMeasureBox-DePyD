package sandbox

import (
	"bufio"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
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
// RT-1043b2 (brief RT-1043b 5.4) allows what the control socket needs and nothing around it:
// socket, bind, listen, accept4, connect, getsockopt, getsockname, getpeername, fchdir,
// lstat64, umask, adjtimex and unshare left this list (socket and unshare in one form only:
// TestMipsStatusRules). What stays refused of their families: socketpair, accept, the message
// calls, setsockopt and shutdown (the brief expected the last two to be needed; the trace
// shows neither), chdir, and every change of a file by its path.
// M-01 (internal/probe/sock, the ICMP echo socket): sendto and recvmsg left this list, and
// setsockopt is allowed in three forms only (TestMipsEchoSocketRules). What stays refused:
// socketpair, accept, recvfrom, sendmsg and the multi-message calls, shutdown.
// SPD-1 (internal/netx, the speed engines' sockets): sendto, recvfrom and recvmsg left this list,
// and setsockopt is allowed in its ruled forms only (TestMipsNetSocketRules). What stays refused:
// socketpair, accept, sendmsg and the multi-message calls, shutdown.
var neverAllowed = []string{
	"bpf", "setns", "ptrace", "mount", "umount2", "pivot_root", "chroot",
	"init_module", "finit_module", "delete_module", "kexec_load", "execve", "execveat",
	"process_vm_readv", "process_vm_writev", "perf_event_open", "userfaultfd",
	"keyctl", "add_key", "request_key", "swapon", "swapoff", "reboot", "open_by_handle_at",
	"setuid", "setgid", "setreuid", "setregid", "setresuid", "setresgid", "setgroups",
	"chmod", "fchmodat", "chown", "lchown", "fchownat",
	"seccomp", "fork", "syscall",
	"socketpair", "accept", "sendmsg", "sendmmsg", "recvmmsg", "shutdown",
	"chdir", "rename", "unlink", "truncate", "ftruncate", "settimeofday", "clock_settime", "clock_adjtime",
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
var statefileCalls = []string{"fchmod", "fchown", "flock", "fsync", "getdents64", "renameat", "unlinkat"}

// socketCalls: what RT-1043b2 added for the control socket and the clock-sync state, allowed
// whatever their arguments are (allow_linux_mips.txt names the caller of each).
var socketCalls = []string{"accept4", "adjtimex", "bind", "connect", "fchdir", "getpeername", "getsockname", "getsockopt",
	"listen", "lstat64", "umask"}

// netCalls: what SPD-1 added (and M-01's ICMP echo socket needs: sendto, recvmsg), allowed whatever their arguments are: the datagram calls act on a
// socket the process has (socket(2) makes only the forms of TestMipsNetSocketRules), and
// fstatfs64 reads the file system type of a descriptor (the stick's folder, round 2 F6). They do
// not keep nmbd from listening on the network: bind, listen and accept4 are unruled (see the
// allow list's residual risk).
var netCalls = []string{"fstatfs64", "recvfrom", "recvmsg", "sendto"}

// FIX-eperm (KF-0510): the probe counts a sendto that fails with EPERM as line loss
// (lost_unsendable, internal/probe/engine/send.go), and EPERM is also this filter's default
// answer (defaultAction). sendto must therefore stay allowed whatever its arguments are: an
// argument rule on it would turn the filter's own refusals into fake outages. This checks every
// argument, not only the first.
func TestMipsSendtoHasNoArgumentRule(t *testing.T) {
	nr, ok := sysnumTable(t)["sendto"]
	if !ok {
		t.Fatalf("sendto is not in %s", sysnumFile)
	}
	prog, err := build(filterSpec())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < seccompArgs; i++ {
		for _, v := range []uint64{0, 1, 0xffffffff} {
			var args [seccompArgs]uint64
			args[i] = v
			if got := run(t, prog, call{arch: auditArch, nr: nr, args: args}); got != seccompRetAllow {
				t.Errorf("sendto with argument %d = %#x: %#x, want allow (an EPERM here reads as line loss)", i, v, got)
			}
		}
	}
}

// ruledCalls: allowed in one form only (TestMipsStatusRules, TestMipsGetrandomRule,
// TestMipsDup3Rule, TestMipsNetSocketRules).
var ruledCalls = []string{"dup3", "getrandom", "getrusage", "setsockopt", "socket", "unshare"}

// B-R15: the calls the router daemon's file writes and its control socket need are allowed,
// and the allow list of traced calls is exactly the reviewed names: a name added to the list
// without this review fails here.
func TestMipsStatefileCallsAllowed(t *testing.T) {
	tbl := sysnumTable(t)
	prog, err := build(filterSpec())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append(append(append([]string{}, statefileCalls...), socketCalls...), netCalls...) {
		nr, ok := tbl[name]
		if !ok {
			t.Fatalf("%s is not in %s", name, sysnumFile)
		}
		for _, arg0 := range []uint64{0, 1, 0xffffffff} {
			if got := run(t, prog, call{arch: auditArch, nr: nr, args: [seccompArgs]uint64{arg0}}); got != seccompRetAllow {
				t.Errorf("%s (%d) with first argument %#x: %#x, want allow", name, nr, arg0, got)
			}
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
	reviewed := append(append(append(append([]string{}, statefileCalls...), socketCalls...), netCalls...), ruledCalls...)
	sort.Strings(reviewed)
	if strings.Join(listed, " ") != strings.Join(reviewed, " ") {
		t.Fatalf("allow_linux_mips.txt lists %v, reviewed here: %v", listed, reviewed)
	}
}

// B-R15, B-R14 (brief RT-1043b 5.4), on the router's own generated program: unshare is allowed
// with exactly CLONE_FS and refused with every other value (each namespace flag alone and
// together with CLONE_FS, no flag, the other sharing flags, all ones); socket is allowed with
// the domain AF_UNIX whatever the type and the protocol are, and refused for every other
// domain (the network ones, netlink, packet, 0). The other arguments are all ones: only the
// ruled one may decide. The rules are these two calls' alone: the numbers are pinned.
func TestMipsStatusRules(t *testing.T) {
	const nrSocket, nrUnshare, cloneFS, afUnix = 4183, 4303, 0x200, 1
	tbl := sysnumTable(t)
	if tbl["socket"] != nrSocket || tbl["unshare"] != nrUnshare || syscall.SYS_SOCKET != nrSocket || syscall.SYS_UNSHARE != nrUnshare ||
		syscall.CLONE_FS != cloneFS || syscall.AF_UNIX != afUnix {
		t.Fatalf("socket %d, unshare %d in the table", tbl["socket"], tbl["unshare"])
	}
	prog := mustBuild(t, filterSpec())
	ask := func(nr uint32, arg0 uint64) uint32 {
		ones := ^uint64(0)
		return run(t, prog, call{arch: auditArch, nr: nr, args: [seccompArgs]uint64{arg0, ones, ones, ones, ones, ones}})
	}
	if got := ask(nrUnshare, cloneFS); got != seccompRetAllow {
		t.Errorf("unshare(CLONE_FS): %#x, want allow", got)
	}
	refusedFlags := []uint64{0, 0x100, 0x400, 0x800, 0x40000, cloneFS | 0x400, 0xffffffff, cloneFS << 32, ^uint64(0)}
	for _, f := range []uint64{syscall.CLONE_NEWNS, syscall.CLONE_NEWUSER, syscall.CLONE_NEWPID, syscall.CLONE_NEWNET,
		syscall.CLONE_NEWUTS, syscall.CLONE_NEWIPC, syscall.CLONE_NEWCGROUP, syscall.CLONE_NEWTIME} {
		refusedFlags = append(refusedFlags, f, f|cloneFS)
	}
	for _, f := range refusedFlags {
		if got := ask(nrUnshare, f); got != retEPERM {
			t.Errorf("unshare(%#x): %#x, want EPERM", f, got)
		}
	}
	if got := ask(nrSocket, afUnix); got != seccompRetAllow {
		t.Errorf("socket(AF_UNIX): %#x, want allow", got)
	}
	for _, domain := range []uint64{0, syscall.AF_INET, syscall.AF_INET6, syscall.AF_NETLINK, syscall.AF_PACKET, 3, 0x101, 0xffffffff,
		afUnix << 32, ^uint64(0)} {
		if got := ask(nrSocket, domain); got != retEPERM {
			t.Errorf("socket(domain %#x): %#x, want EPERM", domain, got)
		}
	}
}

// RT-1043b2a, on the router's own generated program: getrandom is allowed with the flags value
// 0 and refused with every other (GRND_NONBLOCK 1, GRND_RANDOM 2, GRND_INSECURE 4, their sums,
// a value in the upper half only, all ones), whatever the buffer and its length are. The flags
// are the third argument; a rule on another argument would let the first case fail (the
// other arguments are all ones). The number is pinned against the kernel table.
func TestMipsGetrandomRule(t *testing.T) {
	const nrGetrandom = 4353
	if tbl := sysnumTable(t); tbl["getrandom"] != nrGetrandom || sysGetrandom != nrGetrandom {
		t.Fatalf("getrandom: table %d, constant %d, want %d", tbl["getrandom"], sysGetrandom, nrGetrandom)
	}
	prog := mustBuild(t, filterSpec())
	ask := func(flags uint64) uint32 {
		ones := ^uint64(0)
		return run(t, prog, call{arch: auditArch, nr: nrGetrandom, args: [seccompArgs]uint64{ones, ones, flags, ones, ones, ones}})
	}
	if got := ask(0); got != seccompRetAllow {
		t.Errorf("getrandom(flags 0): %#x, want allow", got)
	}
	for _, flags := range []uint64{1, 2, 3, 4, 5, 6, 7, 8, 0x80000000, 0xffffffff, ^uint64(0)} {
		if got := ask(flags); got != retEPERM {
			t.Errorf("getrandom(flags %#x): %#x, want EPERM", flags, got)
		}
	}
	// The buffer and the length do not decide: zero there, flags 0, is allowed as well.
	if got := run(t, prog, call{arch: auditArch, nr: nrGetrandom}); got != seccompRetAllow {
		t.Errorf("getrandom(0, 0, 0): %#x, want allow", got)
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

// B4-R6 (RT-1043b4), on the router's own generated program: dup3 is allowed onto descriptor 2
// only, whatever the old descriptor and the flags are; every other new descriptor is refused.
// dup and dup2 stay refused.
func TestMipsDup3Rule(t *testing.T) {
	const nrDup, nrDup2, nrDup3 = 4041, 4063, 4327
	tbl := sysnumTable(t)
	if tbl["dup3"] != nrDup3 || syscall.SYS_DUP3 != nrDup3 || tbl["dup"] != nrDup || tbl["dup2"] != nrDup2 {
		t.Fatalf("dup3 %d, dup %d, dup2 %d in the table", tbl["dup3"], tbl["dup"], tbl["dup2"])
	}
	prog := mustBuild(t, filterSpec())
	ones := ^uint64(0)
	for _, old := range []uint64{0, 5, ones} {
		for _, flags := range []uint64{0, syscall.O_CLOEXEC, ones} {
			if got := run(t, prog, call{arch: auditArch, nr: nrDup3, args: [seccompArgs]uint64{old, 2, flags, ones, ones, ones}}); got != seccompRetAllow {
				t.Errorf("dup3(%#x, 2, %#x): %#x, want allow", old, flags, got)
			}
		}
	}
	for _, newfd := range []uint64{0, 1, 3, 64, 0xffffffff, 2 << 32, ones} {
		if got := run(t, prog, call{arch: auditArch, nr: nrDup3, args: [seccompArgs]uint64{5, newfd, 0, ones, ones, ones}}); got != retEPERM {
			t.Errorf("dup3(5, %#x, 0): %#x, want EPERM", newfd, got)
		}
	}
	for _, nr := range []uint32{nrDup, nrDup2} {
		if got := run(t, prog, call{arch: auditArch, nr: nr, args: [seccompArgs]uint64{5, 2}}); got != retEPERM {
			t.Errorf("call %d (dup or dup2) onto 2: %#x, want EPERM", nr, got)
		}
	}
}

// M04A-R15: getrusage is allowed with RUSAGE_SELF (0) only, the iPerf3 engine's process CPU
// time; RUSAGE_CHILDREN (-1), RUSAGE_THREAD (1) and anything else are refused, whatever the
// other arguments are.
func TestMipsGetrusageRule(t *testing.T) {
	const nrGetrusage = 4077
	if tbl := sysnumTable(t); tbl["getrusage"] != nrGetrusage || syscall.SYS_GETRUSAGE != nrGetrusage {
		t.Fatalf("getrusage: table %d, want %d", tbl["getrusage"], nrGetrusage)
	}
	prog := mustBuild(t, filterSpec())
	ask := func(who uint64) uint32 {
		ones := ^uint64(0)
		return run(t, prog, call{arch: auditArch, nr: nrGetrusage, args: [seccompArgs]uint64{who, ones, ones, ones, ones, ones}})
	}
	if got := ask(0); got != seccompRetAllow {
		t.Errorf("getrusage(RUSAGE_SELF): %#x, want allow", got)
	}
	for _, who := range []uint64{1, 0xffffffff, ^uint64(0), 2} { // o32 arguments are 32 bits
		if got := ask(who); got != retEPERM {
			t.Errorf("getrusage(%#x): %#x, want EPERM", who, got)
		}
	}
}

// M-01, on the router's own generated program: socket allows AF_UNIX in any form and, of the
// network sockets, only the ICMP echo socket (AF_INET, SOCK_DGRAM with SOCK_NONBLOCK and
// SOCK_CLOEXEC allowed beside it, IPPROTO_ICMP); a raw ICMP socket, UDP, TCP, IPv6, packet
// and netlink sockets stay refused. setsockopt allows SOL_SOCKET with SO_TIMESTAMPNS_NEW,
// SO_TIMESTAMPNS_OLD and SO_RCVBUF and nothing else (TestMipsEchoSockoptRule). The constants
// are pinned against the kernel table and golang.org/x/sys/unix.
func TestMipsEchoSocketRules(t *testing.T) {
	const nrSocket = 4183
	if tbl := sysnumTable(t); tbl["socket"] != nrSocket {
		t.Fatalf("socket %d in the table", tbl["socket"])
	}
	if soTimestampnsNew != unix.SO_TIMESTAMPNS_NEW || soTimestampnsOld != unix.SO_TIMESTAMPNS_OLD ||
		syscall.SO_RCVBUF != unix.SO_RCVBUF || syscall.SOL_SOCKET != 0xffff || syscall.SOCK_DGRAM != 1 ||
		syscall.SOCK_NONBLOCK != 0x80 || syscall.SOCK_CLOEXEC != 0x80000 || ipprotoICMP != 1 {
		t.Fatal("a constant of the rules is not the mips value")
	}
	ask := asker(t)
	const inet, dgram, stream, raw, flags = syscall.AF_INET, syscall.SOCK_DGRAM, syscall.SOCK_STREAM, syscall.SOCK_RAW,
		syscall.SOCK_NONBLOCK | syscall.SOCK_CLOEXEC
	allowed := [][3]uint64{{inet, dgram, 1}, {inet, dgram | flags, 1}, {inet, dgram | syscall.SOCK_CLOEXEC, 1},
		{syscall.AF_UNIX, stream | flags, 0}, {syscall.AF_UNIX, ^uint64(0), ^uint64(0)},
		{inet, dgram, 0}, {inet, stream, 6}} // the last two: SPD-1's UDP and TCP sockets (TestMipsNetSocketRules)
	refused := [][3]uint64{{inet, raw, 1}, {inet, raw | flags, 1}, {inet, dgram, 17},
		{inet, dgram, 255}, {inet, dgram | 0x40, 1}, {inet, dgram, 2}, {syscall.AF_INET6, dgram, 58},
		{syscall.AF_PACKET, dgram, 0}, {syscall.AF_NETLINK, dgram, 0}, {inet, ^uint64(0), 1}, {inet | 1<<8, dgram, 1}}
	for want, cases := range map[uint32][][3]uint64{seccompRetAllow: allowed, retEPERM: refused} {
		for _, a := range cases {
			if got := ask(nrSocket, a[0], a[1], a[2]); got != want {
				t.Errorf("socket(%#x, %#x, %#x): %#x, want %#x", a[0], a[1], a[2], got, want)
			}
		}
	}
}

// asker asks the router's generated program about a call with three arguments, the others all
// ones.
func asker(t *testing.T) func(nr uint32, a0, a1, a2 uint64) uint32 {
	prog := mustBuild(t, filterSpec())
	return func(nr uint32, a0, a1, a2 uint64) uint32 {
		ones := ^uint64(0)
		return run(t, prog, call{arch: auditArch, nr: nr, args: [seccompArgs]uint64{a0, a1, a2, ones, ones, ones}})
	}
}

// M-01: setsockopt in three forms only (see TestMipsEchoSocketRules).
func TestMipsEchoSockoptRule(t *testing.T) {
	const nrSetsockopt = 4181
	if tbl := sysnumTable(t); tbl["setsockopt"] != nrSetsockopt || syscall.SYS_SETSOCKOPT != nrSetsockopt {
		t.Fatalf("setsockopt %d in the table", tbl["setsockopt"])
	}
	ask := asker(t)
	// SO_RCVBUF, SO_BINDTODEVICE and SO_SNDBUF are SPD-1's too (TestMipsNetSocketRules)
	for _, opt := range []uint64{soTimestampnsNew, soTimestampnsOld, syscall.SO_RCVBUF, syscall.SO_BINDTODEVICE, syscall.SO_SNDBUF} {
		if got := ask(nrSetsockopt, 3, syscall.SOL_SOCKET, opt); got != seccompRetAllow {
			t.Errorf("setsockopt(SOL_SOCKET, %#x): %#x, want allow", opt, got)
		}
	}
	for _, lo := range [][2]uint64{{syscall.SOL_SOCKET, syscall.SO_RCVBUFFORCE},
		{syscall.SOL_SOCKET, syscall.SO_PRIORITY}, {syscall.SOL_SOCKET, syscall.SO_ATTACH_FILTER},
		{syscall.IPPROTO_IP, syscall.IP_TOS}, {syscall.IPPROTO_IP, syscall.IP_HDRINCL}, {0, syscall.SO_RCVBUF}, {syscall.SOL_SOCKET, 0}} {
		if got := ask(nrSetsockopt, 3, lo[0], lo[1]); got != retEPERM {
			t.Errorf("setsockopt(%#x, %#x): %#x, want EPERM", lo[0], lo[1], got)
		}
	}
}
