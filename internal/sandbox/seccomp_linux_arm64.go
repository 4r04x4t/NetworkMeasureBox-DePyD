package sandbox

// linux/arm64 (package P-10a-1): the numbers of the generic table (scripts/syscall.tbl); the
// filter itself is seccomp_general_linux.go.
// AUDIT_ARCH_AARCH64 = EM_AARCH64 | __AUDIT_ARCH_64BIT | __AUDIT_ARCH_LE (linux/audit.h).
const (
	sysSeccomp   = 277
	sysGetrandom = 278
	auditArch    = 0xC00000B7
)
