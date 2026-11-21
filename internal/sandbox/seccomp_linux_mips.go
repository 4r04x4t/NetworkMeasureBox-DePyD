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
)

//go:generate go run ../../tools/router/seccompgen gen -dir .

// filterSpec is the router's filter: the generated lists, and three calls in one form only:
// clone with CLONE_THREAD and without a namespace flag (the runtime's thread creation, and
// nothing else); unshare with exactly CLONE_FS (statefile's folder thread: its own working
// folder, no namespace); socket with the domain AF_UNIX (the control socket; no network
// socket of any kind, so CAP_NET_RAW stays out of reach). RT-1043b2, brief RT-1043b 5.4.
func filterSpec() spec {
	return spec{
		arch: auditArch,
		rules: []flagRule{
			{nr: syscall.SYS_CLONE, arg: cloneFlagsArg, deny: cloneNewMask, need: cloneThread},
			exactRule(syscall.SYS_UNSHARE, unshareFlagsArg, syscall.CLONE_FS),
			exactRule(syscall.SYS_SOCKET, socketDomainArg, syscall.AF_UNIX),
		},
		noSys: noSysList(),
		allow: allowList(),
		known: knownRanges(),
	}
}
