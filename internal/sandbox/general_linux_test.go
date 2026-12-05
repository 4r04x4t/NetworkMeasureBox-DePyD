//go:build amd64 || arm64 || arm

package sandbox

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// Package P-10a-1: the general build's filter (seccomp_general_linux.go) for the architecture
// this test binary is built for, run through the interpreter of bpf_test.go. The same tests
// run natively on amd64 and, for arm64 and arm, under QEMU user mode and on the Pi.

// x32Bit is __X32_SYSCALL_BIT (arch/x86/include/uapi/asm/unistd.h).
const x32Bit = 0x40000000

// generalTable reads this architecture's committed table (name to number).
func generalTable(t *testing.T) map[string]uint32 {
	t.Helper()
	f, err := os.Open("sysnum_linux_" + runtime.GOARCH + ".txt")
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
	if len(tbl) < 300 {
		t.Fatalf("table of %d names", len(tbl))
	}
	return tbl
}

// The numbers the package writes down itself are the kernel table's and x/sys/unix's.
func TestGeneralConstants(t *testing.T) {
	tbl := generalTable(t)
	want := map[string]uint32{"seccomp": sysSeccomp, "getrandom": sysGetrandom, "prctl": syscall.SYS_PRCTL,
		"clone": syscall.SYS_CLONE, "unshare": syscall.SYS_UNSHARE, "dup3": syscall.SYS_DUP3,
		"getrusage": syscall.SYS_GETRUSAGE, "socket": syscall.SYS_SOCKET, "setsockopt": syscall.SYS_SETSOCKOPT,
		"execve": syscall.SYS_EXECVE, "ptrace": syscall.SYS_PTRACE, "clone3": unix.SYS_CLONE3}
	for n, v := range want {
		if tbl[n] != v {
			t.Errorf("%s: table %d, package %d", n, tbl[n], v)
		}
	}
	if sysSeccomp != unix.SYS_SECCOMP || sysGetrandom != unix.SYS_GETRANDOM {
		t.Errorf("seccomp %d (x/sys %d), getrandom %d (x/sys %d)", sysSeccomp, unix.SYS_SECCOMP, sysGetrandom, unix.SYS_GETRANDOM)
	}
	arch := map[string]uint32{"amd64": unix.AUDIT_ARCH_X86_64, "arm64": unix.AUDIT_ARCH_AARCH64, "arm": unix.AUDIT_ARCH_ARM}
	if auditArch != arch[runtime.GOARCH] {
		t.Errorf("auditArch %#x, linux/audit.h has %#x for %s", auditArch, arch[runtime.GOARCH], runtime.GOARCH)
	}
	if soTimestampnsNew != unix.SO_TIMESTAMPNS_NEW || soTimestampnsOld != unix.SO_TIMESTAMPNS_OLD {
		t.Errorf("timestamp options %d, %d", soTimestampnsNew, soTimestampnsOld)
	}
	if cloneFlagsArg != 0 || prSetNoNewPrivs != unix.PR_SET_NO_NEW_PRIVS {
		t.Error("clone flags argument or PR_SET_NO_NEW_PRIVS")
	}
}

// generalNeverAllowed: calls the general build's filter must answer EPERM on every one of the
// three architectures: no other program, no namespace, no module, no tracing, no mount, no
// change of identity, no change of owner or mode by path, no new filter, no I/O ring.
// (A name one table lacks is listed in generalAbsent for that architecture.)
var generalNeverAllowed = []string{
	"bpf", "setns", "ptrace", "mount", "umount2", "pivot_root", "chroot",
	"init_module", "finit_module", "delete_module", "kexec_load", "execve", "execveat",
	"process_vm_readv", "process_vm_writev", "perf_event_open", "userfaultfd",
	"keyctl", "add_key", "request_key", "swapon", "swapoff", "reboot", "open_by_handle_at",
	"setuid", "setgid", "setreuid", "setregid", "setresuid", "setresgid", "setgroups",
	"fchmodat", "fchownat", "seccomp", "socketpair", "sendmsg", "sendmmsg", "recvmmsg", "shutdown",
	"chdir", "truncate", // ftruncate is allowed since S-02x: the history database truncates its WAL and -shm by descriptor
	"settimeofday", "clock_settime", "clock_adjtime",
	"io_uring_setup", "io_uring_enter", "io_uring_register", "memfd_create", "mknodat",
	"symlinkat", "linkat", "mkdirat", "setxattr", "fsetxattr", "capset", "personality",
	"open_tree", "move_mount", "fsopen", "fsmount", "pidfd_open", "pidfd_getfd", "landlock_restrict_self",
}

// generalByPath: the calls by path of the older tables (amd64 and arm have them, arm64 does
// not): refused where they exist.
var generalByPath = []string{"chmod", "chown", "lchown", "rename", "unlink", "fork", "vfork", "accept",
	"mkdir", "rmdir", "symlink", "link", "mknod", "creat", "dup2", "dup", "truncate64", // ftruncate64: allowed on arm since S-02x (the history database)

	"socketcall", "ipc", "syscall", "chown32", "lchown32", "setuid32", "setgid32"}

// M5 for the general build: the never-allowed calls get EPERM, clone3 ENOSYS, a number
// outside the table ENOSYS, and the runtime's basics are allowed.
func TestGeneralFilter(t *testing.T) {
	tbl := generalTable(t)
	prog := mustBuild(t, filterSpec())
	answer := func(nr uint32, arg0 uint64) uint32 {
		return run(t, prog, call{arch: auditArch, nr: nr, args: [seccompArgs]uint64{arg0}})
	}
	for _, name := range generalNeverAllowed {
		nr, ok := tbl[name]
		if !ok {
			t.Errorf("%s is not in the table of %s", name, runtime.GOARCH)
			continue
		}
		if got := answer(nr, 0); got != retEPERM {
			t.Errorf("%s (%d): %#x, want EPERM", name, nr, got)
		}
	}
	byPath := 0
	for _, name := range generalByPath {
		nr, ok := tbl[name]
		if !ok {
			continue
		}
		byPath++
		if got := answer(nr, 0); got != retEPERM {
			t.Errorf("%s (%d): %#x, want EPERM", name, nr, got)
		}
	}
	if byPath == 0 { // every table has dup at least
		t.Errorf("none of the old calls is in the table of %s", runtime.GOARCH)
	}
	if got := answer(tbl["clone3"], 0); got != retENOSYS {
		t.Errorf("clone3: %#x, want ENOSYS", got)
	}
	for _, nr := range []uint32{470, 511, 512, 547, 1000, 4001, 0x0f0002, 0x0f0005, 0x900001, 0xffffffff} {
		if got := answer(nr, 0); got != retENOSYS {
			t.Errorf("number %#x outside the table: %#x, want ENOSYS", nr, got)
		}
	}
	for _, name := range []string{"futex", "kill", "tgkill", "rt_sigreturn", "rt_sigaction", "exit_group", "write", "read",
		"munmap", "madvise", "sigaltstack", "nanosleep", "epoll_pwait", "sched_yield", "clock_gettime"} {
		if got := answer(tbl[name], 0); got != seccompRetAllow {
			t.Errorf("%s: %#x, want allow", name, got)
		}
	}
}

// The other ABIs of each kernel (seccomp(2), "the arch field"; brief P-10a-1 notes): a call
// that arrives with another arch value ends the process, whatever its number; and on x86-64
// no number with __X32_SYSCALL_BIT, and none of the x32-only numbers 512-547, is allowed:
// each gets ENOSYS, also the x32 form of every allowed call.
func TestGeneralOtherABIs(t *testing.T) {
	s := filterSpec()
	prog := mustBuild(t, s)
	foreign := []uint32{unix.AUDIT_ARCH_I386, unix.AUDIT_ARCH_X86_64, unix.AUDIT_ARCH_ARM, unix.AUDIT_ARCH_AARCH64,
		unix.AUDIT_ARCH_ARMEB, unix.AUDIT_ARCH_MIPS, unix.AUDIT_ARCH_MIPSEL, unix.AUDIT_ARCH_RISCV64, 0, 0xffffffff}
	for _, arch := range foreign {
		if arch == auditArch {
			continue
		}
		for _, nr := range append([]uint32{0, 1, 3, 4, syscall.SYS_EXECVE, 0xffffffff}, s.allow...) {
			if got := run(t, prog, call{arch: arch, nr: nr}); got != seccompRetKillProcess {
				t.Fatalf("arch %#x, call %d: %#x, want the process killed", arch, nr, got)
			}
		}
	}
	for _, nr := range s.allow {
		if nr&x32Bit != 0 || nr >= 512 {
			t.Fatalf("allowed number %#x is not a number of the native table", nr)
		}
		if got := run(t, prog, call{arch: auditArch, nr: nr | x32Bit, args: [seccompArgs]uint64{goThreadFlags}}); got != retENOSYS {
			t.Errorf("call %d with __X32_SYSCALL_BIT: %#x, want ENOSYS", nr, got)
		}
	}
	for nr := uint32(512); nr <= 547; nr++ {
		for _, n := range []uint32{nr, nr | x32Bit} {
			if got := run(t, prog, call{arch: auditArch, nr: n}); got != retENOSYS {
				t.Errorf("x32 number %#x: %#x, want ENOSYS", n, got)
			}
		}
	}
}

// clone makes a thread or nothing, as on the router: the runtime's flags pass; a fork, a bare
// clone, vfork's flags and every namespace flag get EPERM. The upper half of the argument is
// not looked at: the kernel drops it (kernel/fork.c, lower_32_bits).
func TestGeneralCloneRule(t *testing.T) {
	prog := mustBuild(t, filterSpec())
	clone := func(flags uint64) uint32 {
		return run(t, prog, call{arch: auditArch, nr: syscall.SYS_CLONE, args: [seccompArgs]uint64{flags}})
	}
	if got := clone(goThreadFlags); got != seccompRetAllow {
		t.Errorf("clone as the runtime calls it: %#x", got)
	}
	// with CLONE_SETTLS, CLONE_PARENT_SETTID and CLONE_CHILD_CLEARTID, as libc and newer runtimes add
	if got := clone(goThreadFlags | syscall.CLONE_SETTLS | syscall.CLONE_PARENT_SETTID | syscall.CLONE_CHILD_CLEARTID); got != seccompRetAllow {
		t.Errorf("clone of a thread with TLS: %#x", got)
	}
	for _, f := range []uint64{uint64(syscall.SIGCHLD), 0, syscall.CLONE_VFORK | syscall.CLONE_VM | syscall.CLONE_PIDFD,
		goThreadFlags &^ syscall.CLONE_THREAD} {
		if got := clone(f); got != retEPERM {
			t.Errorf("clone(%#x) without CLONE_THREAD: %#x, want EPERM", f, got)
		}
	}
	for _, f := range []uint64{syscall.CLONE_NEWNS, syscall.CLONE_NEWUSER, syscall.CLONE_NEWPID, syscall.CLONE_NEWNET,
		syscall.CLONE_NEWUTS, syscall.CLONE_NEWIPC, syscall.CLONE_NEWCGROUP, syscall.CLONE_NEWTIME} {
		if got := clone(f | goThreadFlags); got != retEPERM {
			t.Errorf("clone with flag %#x: %#x, want EPERM", f, got)
		}
	}
}

// The four calls with one allowed form: unshare(CLONE_FS), getrandom(.., 0), dup3(.., 2, ..),
// getrusage(RUSAGE_SELF).
func TestGeneralExactRules(t *testing.T) {
	prog := mustBuild(t, filterSpec())
	at := func(nr uint32, arg int, v uint64) uint32 {
		c := call{arch: auditArch, nr: nr}
		c.args[arg] = v
		return run(t, prog, c)
	}
	for _, c := range []struct {
		name string
		nr   uint32
		arg  int
		ok   uint64
		bad  []uint64
	}{
		{"unshare", syscall.SYS_UNSHARE, unshareFlagsArg, syscall.CLONE_FS, []uint64{0, syscall.CLONE_NEWUSER, syscall.CLONE_NEWNET,
			syscall.CLONE_NEWNS, syscall.CLONE_FS | syscall.CLONE_NEWUSER, syscall.CLONE_FS | syscall.CLONE_FILES}},
		{"getrandom", sysGetrandom, getrandomFlagsArg, 0, []uint64{1, 2, 4, 7}},
		{"dup3", syscall.SYS_DUP3, dup3NewFDArg, 2, []uint64{0, 1, 3, 4, 255}},
		{"getrusage", syscall.SYS_GETRUSAGE, getrusageWhoArg, 0, []uint64{1, 0xffffffff}}, // RUSAGE_THREAD, RUSAGE_CHILDREN (-1)
	} {
		if got := at(c.nr, c.arg, c.ok); got != seccompRetAllow {
			t.Errorf("%s in its one form: %#x, want allow", c.name, got)
		}
		for _, v := range c.bad {
			if got := at(c.nr, c.arg, v); got != retEPERM {
				t.Errorf("%s with %#x: %#x, want EPERM", c.name, v, got)
			}
		}
	}
}

// socket: the control socket's domain, the TCP and UDP sockets of Go's net package and of the
// iPerf3 engine, the probe's echo socket, and net.Interfaces' NETLINK_ROUTE socket (S-02w);
// nothing else, in particular no raw, packet, other netlink or MPTCP socket.
func TestGeneralSocketRule(t *testing.T) {
	prog := mustBuild(t, filterSpec())
	sock := func(domain, typ, proto uint64) uint32 {
		return run(t, prog, call{arch: auditArch, nr: syscall.SYS_SOCKET, args: [seccompArgs]uint64{domain, typ, proto}})
	}
	const flags = syscall.SOCK_NONBLOCK | syscall.SOCK_CLOEXEC
	for _, ok := range [][3]uint64{
		{syscall.AF_UNIX, syscall.SOCK_STREAM | flags, 0}, {syscall.AF_UNIX, syscall.SOCK_DGRAM, 0},
		{syscall.AF_INET, syscall.SOCK_STREAM | flags, 0}, {syscall.AF_INET, syscall.SOCK_STREAM, syscall.IPPROTO_TCP},
		{syscall.AF_INET6, syscall.SOCK_STREAM | flags, syscall.IPPROTO_TCP}, {syscall.AF_INET6, syscall.SOCK_STREAM | flags, 0},
		{syscall.AF_INET, syscall.SOCK_DGRAM | flags, syscall.IPPROTO_ICMP},
		{syscall.AF_INET6, syscall.SOCK_DGRAM | flags, syscall.IPPROTO_ICMPV6}, // the traceroute (G3a)
		{syscall.AF_INET, syscall.SOCK_DGRAM | flags, 0}, {syscall.AF_INET6, syscall.SOCK_DGRAM | flags, 0},
		// net.Interfaces' NETLINK_ROUTE socket (package S-02w)
		{syscall.AF_NETLINK, syscall.SOCK_RAW | syscall.SOCK_CLOEXEC, syscall.NETLINK_ROUTE}, {syscall.AF_NETLINK, syscall.SOCK_RAW, 0},
	} {
		if got := sock(ok[0], ok[1], ok[2]); got != seccompRetAllow {
			t.Errorf("socket(%d, %#x, %d): %#x, want allow", ok[0], ok[1], ok[2], got)
		}
	}
	for _, bad := range [][3]uint64{
		// netlink only as NETLINK_ROUTE over SOCK_RAW: no other protocol, no datagram socket
		{syscall.AF_NETLINK, syscall.SOCK_DGRAM | flags, 0}, {syscall.AF_NETLINK, syscall.SOCK_DGRAM, syscall.NETLINK_ROUTE},
		{syscall.AF_NETLINK, syscall.SOCK_RAW, syscall.NETLINK_INET_DIAG}, {syscall.AF_NETLINK, syscall.SOCK_RAW, syscall.NETLINK_AUDIT},
		{syscall.AF_NETLINK, syscall.SOCK_RAW, syscall.NETLINK_NETFILTER}, {syscall.AF_NETLINK, syscall.SOCK_RAW, syscall.NETLINK_KOBJECT_UEVENT},
		{syscall.AF_NETLINK, syscall.SOCK_RAW, syscall.NETLINK_GENERIC}, {syscall.AF_NETLINK, syscall.SOCK_RAW, syscall.NETLINK_XFRM},
		{syscall.AF_NETLINK, syscall.SOCK_RAW | 0x100, 0}, {syscall.AF_NETLINK, syscall.SOCK_SEQPACKET, 0},
		// a UDP socket only with protocol 0, as Go's net makes it; no MPTCP socket (262)
		{syscall.AF_INET, syscall.SOCK_DGRAM, syscall.IPPROTO_UDP}, {syscall.AF_INET, syscall.SOCK_STREAM | flags, 262},
		{syscall.AF_PACKET, syscall.SOCK_RAW, 0}, {syscall.AF_PACKET, syscall.SOCK_DGRAM, 0},
		{syscall.AF_INET, syscall.SOCK_RAW, syscall.IPPROTO_ICMP}, {syscall.AF_INET, syscall.SOCK_RAW, syscall.IPPROTO_RAW},
		{syscall.AF_INET6, syscall.SOCK_RAW, syscall.IPPROTO_ICMPV6}, {syscall.AF_INET, syscall.SOCK_DGRAM, syscall.IPPROTO_ICMPV6},
		{syscall.AF_INET, syscall.SOCK_DGRAM, syscall.IPPROTO_UDPLITE}, {syscall.AF_INET, syscall.SOCK_STREAM, syscall.IPPROTO_SCTP},
		{syscall.AF_INET, syscall.SOCK_SEQPACKET, 0}, {syscall.AF_UNSPEC, syscall.SOCK_STREAM, 0},
		{syscall.AF_BLUETOOTH, syscall.SOCK_RAW, 0}, {syscall.AF_ALG, syscall.SOCK_SEQPACKET, 0}, {40 /* AF_VSOCK */, syscall.SOCK_STREAM, 0},
		// a type with a bit beside SOCK_NONBLOCK and SOCK_CLOEXEC: the rule masks only those two
		// off (verifier finding F2 of round 1: a mask of 0xff passed every other case)
		{syscall.AF_INET, syscall.SOCK_STREAM | 0x100, 0}, {syscall.AF_INET, syscall.SOCK_DGRAM | 0x4000, 0},
		{syscall.AF_INET, syscall.SOCK_STREAM | 0x1000000, 0}, {syscall.AF_INET6, syscall.SOCK_DGRAM | 0x100, 0},
		{syscall.AF_INET, syscall.SOCK_DGRAM | flags | 0x100, syscall.IPPROTO_ICMP},
	} {
		if got := sock(bad[0], bad[1], bad[2]); got != retEPERM {
			t.Errorf("socket(%d, %#x, %d): %#x, want EPERM", bad[0], bad[1], bad[2], got)
		}
	}
}

// setsockopt: the listed options at their levels, and no other.
func TestGeneralSockoptRule(t *testing.T) {
	prog := mustBuild(t, filterSpec())
	opt := func(level, name uint64) uint32 {
		return run(t, prog, call{arch: auditArch, nr: syscall.SYS_SETSOCKOPT, args: [seccompArgs]uint64{3, level, name}})
	}
	allowed := map[[2]uint64]bool{}
	for _, ok := range [][2]uint64{
		{syscall.SOL_SOCKET, syscall.SO_RCVBUF}, {syscall.SOL_SOCKET, syscall.SO_KEEPALIVE}, {syscall.SOL_SOCKET, syscall.SO_REUSEADDR},
		{syscall.SOL_SOCKET, syscall.SO_BROADCAST},
		{syscall.IPPROTO_TCP, syscall.TCP_NODELAY}, {syscall.IPPROTO_TCP, syscall.TCP_KEEPIDLE}, {syscall.IPPROTO_TCP, syscall.TCP_KEEPINTVL},
		{syscall.IPPROTO_TCP, syscall.TCP_KEEPCNT}, {syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY},
		{syscall.SOL_SOCKET, soTimestampnsNew}, {syscall.SOL_SOCKET, soTimestampnsOld},
		// the link watcher's netlink sockets (N-01b): no other SOL_NETLINK option
		{solNetlink, netlinkAddMembership}, {solNetlink, netlinkExtAck}, {solNetlink, netlinkGetStrictChk},
		{syscall.SOL_SOCKET, syscall.SO_RCVBUFFORCE}, {syscall.SOL_SOCKET, syscall.SO_RCVTIMEO},
		// the traceroute's hop limit and error queue (G3a)
		{syscall.IPPROTO_IP, syscall.IP_TTL}, {syscall.IPPROTO_IP, syscall.IP_RECVERR},
		{syscall.IPPROTO_IPV6, syscall.IPV6_UNICAST_HOPS}, {syscall.IPPROTO_IPV6, syscall.IPV6_RECVERR},
		// the speed tests' pin to the measuring uplink (G5c)
		{syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE},
	} {
		allowed[ok] = true
		if got := opt(ok[0], ok[1]); got != seccompRetAllow {
			t.Errorf("setsockopt(level %d, option %d): %#x, want allow", ok[0], ok[1], got)
		}
	}
	for _, level := range []uint64{syscall.SOL_SOCKET, syscall.IPPROTO_IP, syscall.IPPROTO_TCP, syscall.IPPROTO_IPV6, syscall.IPPROTO_ICMP, 270 /* SOL_NETLINK */, 263 /* SOL_PACKET */} {
		for name := uint64(0); name < 80; name++ {
			if allowed[[2]uint64{level, name}] {
				continue
			}
			if got := opt(level, name); got != retEPERM {
				t.Errorf("setsockopt(level %d, option %d): %#x, want EPERM", level, name, got)
			}
		}
	}
}

// Every allowed number and every ENOSYS number is one the table has, and the ranges are the
// table: nothing outside the kernel's 64-bit (or EABI) table can be allowed.
func TestGeneralListsInTable(t *testing.T) {
	have := map[uint32]bool{}
	for _, nr := range generalTable(t) {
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
	for _, r := range s.rules {
		if !have[r.nr] {
			t.Errorf("ruled call %d is not in the table", r.nr)
		}
	}
}

// The self-check of Proof.Check (execve with a null path) gets the answer Check expects from
// this architecture's program, whatever its arguments.
func TestGeneralSelfCheckCallRefused(t *testing.T) {
	prog := mustBuild(t, filterSpec())
	for _, arg0 := range []uint64{0, 1, 0xffffffff} {
		got := run(t, prog, call{arch: auditArch, nr: syscall.SYS_EXECVE, args: [seccompArgs]uint64{arg0}})
		if got != seccompRetErrno|uint32(selfCheckAnswer) {
			t.Errorf("execve(%#x): %#x, want the errno the self-check expects", arg0, got)
		}
	}
}

// notesFile is the brief notes of the package, with the table that justifies every entry.
const notesFile = "../../docs/briefs/P-10a-1-notes.md"

// Every call this architecture's filter allows is a row of the table of the brief notes that
// names the architecture, and the table has no row for this architecture that the filter does
// not allow: the list cannot grow or shrink without its reason being written down.
func TestGeneralEveryAllowedCallIsJustified(t *testing.T) {
	text, err := os.ReadFile(notesFile)
	if err != nil {
		t.Fatal(err)
	}
	noted := map[string]bool{}
	for _, line := range strings.Split(string(text), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 5 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`") {
			continue
		}
		for _, a := range strings.Fields(strings.TrimSpace(cells[2])) {
			if a == runtime.GOARCH {
				noted[strings.Trim(strings.TrimSpace(cells[1]), "`")] = true
			}
		}
	}
	byNr := map[uint32]string{}
	for name, nr := range generalTable(t) {
		byNr[nr] = name
	}
	allowed := map[string]bool{}
	for _, nr := range filterSpec().allow {
		allowed[byNr[nr]] = true
		if !noted[byNr[nr]] {
			t.Errorf("%s (%d) is allowed on %s and has no row in %s", byNr[nr], nr, runtime.GOARCH, notesFile)
		}
	}
	for name := range noted {
		if !allowed[name] {
			t.Errorf("%s has a row for %s in %s and is not allowed", name, runtime.GOARCH, notesFile)
		}
	}
}
