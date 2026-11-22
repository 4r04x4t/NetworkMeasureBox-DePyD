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
)

//go:generate go run ../../tools/router/seccompgen gen -dir .

// filterSpec is the router's filter: the generated lists, and four calls in one form only:
// clone with CLONE_THREAD and without a namespace flag (the runtime's thread creation, and
// nothing else); unshare with exactly CLONE_FS (statefile's folder thread: its own working
// folder, no namespace); socket with the domain AF_UNIX (the control socket; no network
// socket of any kind, so CAP_NET_RAW stays out of reach). RT-1043b2, brief RT-1043b 5.4.
// RT-1043b2a: getrandom with the flags value 0 only (statefile's kernrand: the seeded pool,
// waiting for it; GRND_NONBLOCK, GRND_RANDOM and GRND_INSECURE are refused), so a change of
// the flags in the code cannot pass the filter unseen. RT-1043b4: dup3 onto descriptor 2 only
// (the crash file of the run folder; no other descriptor can be replaced).
func filterSpec() spec {
	return spec{
		arch: auditArch,
		rules: []flagRule{
			{nr: syscall.SYS_CLONE, arg: cloneFlagsArg, deny: cloneNewMask, need: cloneThread},
			exactRule(syscall.SYS_UNSHARE, unshareFlagsArg, syscall.CLONE_FS),
			exactRule(syscall.SYS_SOCKET, socketDomainArg, syscall.AF_UNIX),
			exactRule(sysGetrandom, getrandomFlagsArg, getrandomFlags),
			exactRule(syscall.SYS_DUP3, dup3NewFDArg, dup3NewFD),
		},
		noSys: noSysList(),
		allow: allowList(),
		known: knownRanges(),
	}
}
