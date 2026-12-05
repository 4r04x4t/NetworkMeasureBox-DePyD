//go:build amd64 || arm64 || arm

package sandbox

import "syscall"

// The general build's filter (package P-10a-1, brief P-10a B1; owner decision of 2026-12-02: the
// seccomp sandbox on x86-64 and ARM too, the general nmbd starts only with the filter on). It
// is the router's filter (seccomp_linux_mips.go) with the numbers of linux/amd64, linux/arm64
// and linux/arm (EABI): the same head, the same default answers and the same argument rules.
//
// The architecture and the other ABIs of each kernel:
//   - The first instruction pair compares seccomp_data.arch with this build's AUDIT_ARCH value
//     and ends the whole process on any other (SECCOMP_RET_KILL_PROCESS). That is the answer to
//     a 32-bit entry on a 64-bit kernel: int 0x80 on x86-64 arrives as AUDIT_ARCH_I386, a compat
//     task on arm64 as AUDIT_ARCH_ARM (arch/arm64/include/asm/seccomp.h, SECCOMP_ARCH_COMPAT).
//     The arm build is that compat task on a 64-bit kernel and the native one on a 32-bit
//     kernel: both are AUDIT_ARCH_ARM with the EABI numbers.
//   - x32 on x86-64 has the same arch value and sets __X32_SYSCALL_BIT (0x40000000) in the
//     number (seccomp(2), "the x32 ABI"). The filter allows by equality with numbers of the
//     64-bit table, which never carry the bit, and the table of known numbers ends below 512: a
//     number with the bit, and the x32-only numbers 512-547, are answered ENOSYS like any
//     number the table lacks. No x32 call can be allowed.
//   - OABI on arm: a kernel with CONFIG_OABI_COMPAT has no seccomp filter at all
//     (arch/arm/Kconfig: HAVE_ARCH_SECCOMP_FILTER if AEABI && !OABI_COMPAT), so Install
//     reports Unsupported there and the daemon refuses to start. ARM's private calls
//     (__ARM_NR_BASE 0x0f0000: cacheflush, set_tls) are outside the table: ENOSYS.
//
// The rules look at the low 32 bits of an argument (bpf.go). On the two 64-bit targets that is
// the whole value the kernel uses: clone drops the upper half of its flags
// (kernel/fork.c, lower_32_bits), unshare answers EINVAL to any bit outside its known flags,
// and the other ruled arguments are C ints.
//
// seccomp cannot read a path, so no rule here fences open, openat, unlinkat or renameat to a
// folder. What fences paths: the daemon holds no capability and runs as its own user; the unit
// (packaging/systemd/nmbd.service) gives ProtectSystem=strict, ProtectHome=yes, PrivateTmp=yes and
// NoNewPrivileges=yes, so only its RuntimeDirectory and StateDirectory are writable; and
// internal/statefile opens every file it writes through checked folder handles with
// O_NOFOLLOW. internal/sandbox has no Landlock rules, for the router either.
const (
	// The ruled arguments, the same positions on the three architectures.
	// clone(flags, stack, ...): flags come first on x86-64 and, through CONFIG_CLONE_BACKWARDS,
	// on arm and arm64 (kernel/fork.c).
	cloneFlagsArg     = 0
	unshareFlagsArg   = 0 // unshare(flags)
	getrandomFlagsArg = 2 // getrandom(buf, buflen, flags)
	getrandomFlags    = 0
	dup3NewFDArg      = 1 // dup3(oldfd, newfd, flags)
	dup3NewFD         = 2
	getrusageWhoArg   = 0 // getrusage(who, usage)
	getrusageSelf     = 0
	socketDomainArg   = 0 // socket(domain, type, protocol)
	socketTypeArg     = 1
	socketProtoArg    = 2
	sockoptLevelArg   = 1 // setsockopt(fd, level, optname, optval, optlen)
	sockoptNameArg    = 2
	// socketTypeFlags may stand beside the type; every other bit of the argument decides.
	socketTypeFlags = syscall.SOCK_NONBLOCK | syscall.SOCK_CLOEXEC
	// SO_TIMESTAMPNS_NEW of asm-generic/socket.h (x86, arm and arm64 use the generic file);
	// syscall has none. The old form is syscall.SO_TIMESTAMPNS (35).
	soTimestampnsNew = 64
	soTimestampnsOld = syscall.SO_TIMESTAMPNS
	ipprotoICMP      = syscall.IPPROTO_ICMP
	netlinkRoute     = syscall.NETLINK_ROUTE
	// SOL_NETLINK and its options (linux/netlink.h; syscall has none of them).
	solNetlink           = 270
	netlinkAddMembership = 1
	netlinkExtAck        = 11
	netlinkGetStrictChk  = 12
)

//go:generate go run ../../tools/router/seccompgen gen -arch amd64 -dir .
//go:generate go run ../../tools/router/seccompgen gen -arch arm64 -dir .
//go:generate go run ../../tools/router/seccompgen gen -arch arm -dir .

// filterSpec is the general build's filter: the generated lists of this architecture, and the
// calls the router's filter allows in one form only, in the same form:
// clone with CLONE_THREAD and without a namespace flag (the runtime's thread creation);
// unshare with exactly CLONE_FS (statefile's folder thread); getrandom with the flags value 0;
// dup3 onto descriptor 2 only (the crash file); getrusage with RUSAGE_SELF only (the speed
// engine's CPU time); socket and setsockopt in the forms of socketRule and sockoptRule.
func filterSpec() spec {
	return spec{
		arch: auditArch,
		rules: append([]flagRule{
			{nr: syscall.SYS_CLONE, arg: cloneFlagsArg, deny: cloneNewMask, need: cloneThread},
			exactRule(syscall.SYS_UNSHARE, unshareFlagsArg, syscall.CLONE_FS),
			exactRule(sysGetrandom, getrandomFlagsArg, getrandomFlags),
			exactRule(syscall.SYS_DUP3, dup3NewFDArg, dup3NewFD),
			exactRule(syscall.SYS_GETRUSAGE, getrusageWhoArg, getrusageSelf),
		}, archRules()...),
		alts:  []altRule{socketRule(), sockoptRule()},
		noSys: noSysList(),
		allow: allowList(),
		known: knownRanges(),
	}
}

// socketRule: the forms the traced workload makes, and no other. AF_UNIX in any form (the
// control socket); AF_INET and AF_INET6 as a TCP socket with protocol 0 or IPPROTO_TCP (the
// iPerf3 engine's connections through internal/netx, the web page's listener, the LibreSpeed
// run's HTTPS connections, and the probe sockets of Go's net package at its first use) and as
// a UDP socket with protocol 0 (the foreground LibreSpeed run, package M-17: Go's resolver asks
// the name servers of /etc/resolv.conf over UDP and sorts the answers with connected UDP
// sockets); the probe's ICMP echo socket (AF_INET, SOCK_DGRAM, IPPROTO_ICMP) and the
// traceroute's IPv6 one (AF_INET6, SOCK_DGRAM, IPPROTO_ICMPV6; package G3a); and the
// NETLINK_ROUTE socket of net.Interfaces (AF_NETLINK, SOCK_RAW, protocol 0: package S-02w, the
// general web server's address-to-interface table for [web] trusted_interfaces). That socket
// reads the kernel's link and address lists; every request that changes them needs
// CAP_NET_ADMIN, which the daemon does not hold. Raw and packet sockets, a netlink socket of
// any other protocol or type (NETLINK_SOCK_DIAG, NETLINK_AUDIT, NETLINK_NETFILTER, uevents, a
// datagram one) and every other protocol stay EPERM. The MPTCP socket Go's net package
// tries first for a listener (IPPROTO_MPTCP, 262) is refused too: net falls back to plain TCP
// on any error (src/net/mptcpsock_linux.go, listenMPTCP).
func socketRule() altRule {
	sock := func(domain, typ, proto uint32) []argCond {
		return []argCond{equal(socketDomainArg, domain),
			{arg: socketTypeArg, mask: ^uint32(socketTypeFlags), value: typ},
			equal(socketProtoArg, proto)}
	}
	alts := [][]argCond{{equal(socketDomainArg, syscall.AF_UNIX)}}
	for _, domain := range []uint32{syscall.AF_INET, syscall.AF_INET6} {
		alts = append(alts,
			sock(domain, syscall.SOCK_STREAM, 0),
			sock(domain, syscall.SOCK_STREAM, syscall.IPPROTO_TCP),
			sock(domain, syscall.SOCK_DGRAM, 0))
	}
	alts = append(alts, sock(syscall.AF_INET, syscall.SOCK_DGRAM, ipprotoICMP),
		sock(syscall.AF_INET6, syscall.SOCK_DGRAM, syscall.IPPROTO_ICMPV6),
		sock(syscall.AF_NETLINK, syscall.SOCK_RAW, netlinkRoute))
	return altRule{nr: syscall.SYS_SOCKET, alts: alts}
}

// sockoptRule: the levels and option names the traced workload sets, and no other: what Go's
// net package sets on a TCP connection (TCP_NODELAY and the keep-alive options), on a listener
// (SO_REUSEADDR), on an AF_INET6 socket (IPV6_V6ONLY) and on every datagram socket
// (SO_BROADCAST: its error ends the resolver's UDP dial), and what the probe's socket sets
// (SO_RCVBUF and the two receive timestamp options), and what platform/linux/nl sets on the
// link watcher's NETLINK_ROUTE sockets (package N-01b): NETLINK_EXT_ACK, NETLINK_GET_STRICT_CHK
// and NETLINK_ADD_MEMBERSHIP at level SOL_NETLINK, SO_RCVBUFFORCE (refused without
// CAP_NET_ADMIN; nl then sets SO_RCVBUF) and SO_RCVTIMEO (the receive wait of each read), and
// what the traceroute sets on its datagram sockets (package G3a): the hop limit (IP_TTL,
// IPV6_UNICAST_HOPS) and the error queue (IP_RECVERR, IPV6_RECVERR), and SO_BINDTODEVICE, which
// pins a speed test's sockets to the measuring uplink (package G5c; on a fresh socket the kernel
// asks for no capability). Narrower than the router's rule on purpose: SO_SNDBUF is not here,
// because nothing of the general build sets it today.
func sockoptRule() altRule {
	opt := func(level, name uint32) []argCond {
		return []argCond{equal(sockoptLevelArg, level), equal(sockoptNameArg, name)}
	}
	return altRule{nr: syscall.SYS_SETSOCKOPT, alts: [][]argCond{
		opt(syscall.SOL_SOCKET, syscall.SO_RCVBUF),
		opt(syscall.SOL_SOCKET, syscall.SO_BROADCAST),
		opt(syscall.SOL_SOCKET, syscall.SO_KEEPALIVE),
		opt(syscall.SOL_SOCKET, syscall.SO_REUSEADDR),
		opt(syscall.IPPROTO_TCP, syscall.TCP_NODELAY),
		opt(syscall.IPPROTO_TCP, syscall.TCP_KEEPIDLE),
		opt(syscall.IPPROTO_TCP, syscall.TCP_KEEPINTVL),
		opt(syscall.IPPROTO_TCP, syscall.TCP_KEEPCNT),
		opt(syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY),
		opt(syscall.SOL_SOCKET, soTimestampnsNew),
		opt(syscall.SOL_SOCKET, soTimestampnsOld),
		opt(solNetlink, netlinkAddMembership),
		opt(solNetlink, netlinkExtAck),
		opt(solNetlink, netlinkGetStrictChk),
		opt(syscall.SOL_SOCKET, syscall.SO_RCVBUFFORCE),
		opt(syscall.SOL_SOCKET, syscall.SO_RCVTIMEO),
		opt(syscall.IPPROTO_IP, syscall.IP_TTL),
		opt(syscall.IPPROTO_IP, syscall.IP_RECVERR),
		opt(syscall.IPPROTO_IPV6, syscall.IPV6_UNICAST_HOPS),
		opt(syscall.IPPROTO_IPV6, syscall.IPV6_RECVERR),
		opt(syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE),
	}}
}
