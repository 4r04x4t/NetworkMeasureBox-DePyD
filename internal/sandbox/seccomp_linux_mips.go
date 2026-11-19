package sandbox

// linux/mips (big-endian o32, the router build). seccomp is 4352 in the kernel's
// syscall_o32.tbl (v5.10.221) and missing from Go's frozen syscall package; AUDIT_ARCH_MIPS is
// EM_MIPS (8) with neither __AUDIT_ARCH_LE nor __AUDIT_ARCH_64BIT (linux/audit.h).
const (
	sysSeccomp = 4352
	auditArch  = 8
)

//go:generate go run ../../tools/router/seccompgen gen -dir .
