package sandbox

import "syscall"

// linux/mips (big-endian o32, the router build). seccomp is 4352 in the kernel's
// syscall_o32.tbl (v5.10.221) and missing from Go's frozen syscall package; AUDIT_ARCH_MIPS is
// EM_MIPS (8) with neither __AUDIT_ARCH_LE nor __AUDIT_ARCH_64BIT (linux/audit.h).
const (
	sysSeccomp = 4352
	auditArch  = 8
	// cloneFlagsArg: o32 clone is clone(flags, stack, parent_tid, tls, child_tid)
	// (CONFIG_CLONE_BACKWARDS, kernel/fork.c): the flags are the first argument.
	cloneFlagsArg = 0
	// unshare(flags) and socket(domain, type, protocol): the ruled argument is the first.
	unshareFlagsArg = 0
	socketDomainArg = 0
	// getrandom is 4353 in the same table and missing from Go's frozen syscall package;
	// getrandom(buf, buflen, flags): the ruled argument is the third.
	sysGetrandom      = 4353
	getrandomFlagsArg = 2
	getrandomFlags    = 0
	// dup3(oldfd, newfd, flags): the ruled argument is the second, the new descriptor, which may
	// only be 2 (RT-1043b4: internal/routerd's RedirectStderr puts the crash file there).
	dup3NewFDArg = 1
	dup3NewFD    = 2
	// getrusage(who, usage): the ruled argument is the first, RUSAGE_SELF (0) only (M-04a: the
	// iPerf3 engine's process CPU time; RUSAGE_CHILDREN and RUSAGE_THREAD are refused).
	getrusageWhoArg = 0
	getrusageSelf   = 0
	// socket(domain, type, protocol) and setsockopt(fd, level, optname, optval, optlen): the
	// ruled arguments of M-01's echo socket (internal/probe/sock).
	socketTypeArg    = 1
	socketProtoArg   = 2
	sockoptLevelArg  = 1
	sockoptNameArg   = 2
	socketTypeFlags  = syscall.SOCK_NONBLOCK | syscall.SOCK_CLOEXEC
	soTimestampnsNew = 64 // SO_TIMESTAMPNS_NEW of arch/mips/include/uapi/asm/socket.h; syscall has none (pinned against x/sys/unix)
	soTimestampnsOld = syscall.SO_TIMESTAMPNS
	ipprotoICMP      = syscall.IPPROTO_ICMP
)

//go:generate go run ../../tools/router/seccompgen gen -dir .

// filterSpec is the router's filter: the generated lists, and four calls in one form only:
// clone with CLONE_THREAD and without a namespace flag (the runtime's thread creation, and
// nothing else); unshare with exactly CLONE_FS (statefile's folder thread: its own working
// folder, no namespace); socket with the domain AF_UNIX (the control socket) and, since SPD-1,
// the TCP and UDP forms below; RT-1043b2, brief RT-1043b 5.4.
// RT-1043b2a: getrandom with the flags value 0 only (statefile's kernrand: the seeded pool,
// waiting for it; GRND_NONBLOCK, GRND_RANDOM and GRND_INSECURE are refused), so a change of
// the flags in the code cannot pass the filter unseen. RT-1043b4: dup3 onto descriptor 2 only
// (the crash file of the run folder; no other descriptor can be replaced). M-04a: getrusage
// with RUSAGE_SELF only (the speed engine's CPU time, REQ-RM-0025).
//
// SPD-1 (brief SPD-1 R1-R3): socket keeps AF_UNIX in any form and adds the TCP and UDP sockets of
// Go's net package (netSocketAlts, seccomp_net_linux_mips.go); setsockopt is allowed for the
// options Go's net package and NET-min set, and nothing else (netSockoptAlts).
//
// M-01: one more network socket, the ICMP echo ("ping") socket of internal/probe/sock: AF_INET,
// SOCK_DGRAM (with SOCK_NONBLOCK and SOCK_CLOEXEC allowed beside it), IPPROTO_ICMP; and the two
// socket-level timestamp options it sets (SO_TIMESTAMPNS_NEW, SO_TIMESTAMPNS_OLD; SO_RCVBUF is
// SPD-1's already). A raw ICMP socket stays refused.
func filterSpec() spec {
	return spec{
		arch: auditArch,
		rules: []flagRule{
			{nr: syscall.SYS_CLONE, arg: cloneFlagsArg, deny: cloneNewMask, need: cloneThread},
			exactRule(syscall.SYS_UNSHARE, unshareFlagsArg, syscall.CLONE_FS),
			exactRule(sysGetrandom, getrandomFlagsArg, getrandomFlags),
			exactRule(syscall.SYS_DUP3, dup3NewFDArg, dup3NewFD),
			exactRule(syscall.SYS_GETRUSAGE, getrusageWhoArg, getrusageSelf),
		},
		alts:  []altRule{socketRule(), sockoptRule()},
		noSys: noSysList(),
		allow: allowList(),
		known: knownRanges(),
	}
}

// socketRule: the control socket's domain, one of the network sockets of netSocketAlts, or the
// probe's ICMP echo socket (M-01).
func socketRule() altRule {
	alts := [][]argCond{{equal(socketDomainArg, syscall.AF_UNIX)}}
	alts = append(alts, netSocketAlts()...)
	alts = append(alts, []argCond{equal(socketDomainArg, syscall.AF_INET),
		{arg: socketTypeArg, mask: ^uint32(socketTypeFlags), value: syscall.SOCK_DGRAM}, equal(socketProtoArg, ipprotoICMP)})
	return altRule{nr: syscall.SYS_SOCKET, alts: alts}
}

// sockoptRule: the socket options of netSockoptAlts and the probe's two timestamp options
// (M-01; SO_RCVBUF is in netSockoptAlts once).
func sockoptRule() altRule {
	opt := func(name uint32) []argCond {
		return []argCond{equal(sockoptLevelArg, syscall.SOL_SOCKET), equal(sockoptNameArg, name)}
	}
	return altRule{nr: syscall.SYS_SETSOCKOPT, alts: append(netSockoptAlts(), opt(soTimestampnsNew), opt(soTimestampnsOld))}
}
