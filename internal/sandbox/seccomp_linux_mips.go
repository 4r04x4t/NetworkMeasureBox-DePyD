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
)

//go:generate go run ../../tools/router/seccompgen gen -dir .

// filterSpec is the router's filter: the generated lists, and clone only with CLONE_THREAD
// and without a namespace flag (the runtime's thread creation, and nothing else).
func filterSpec() spec {
	return spec{
		arch:  auditArch,
		rules: []flagRule{{nr: syscall.SYS_CLONE, arg: cloneFlagsArg, deny: cloneNewMask, need: cloneThread}},
		noSys: noSysList(),
		allow: allowList(),
		known: knownRanges(),
	}
}
