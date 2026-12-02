package sandbox

// linux/amd64 (package P-10a-1): the numbers of arch/x86/entry/syscalls/syscall_64.tbl that Go's
// frozen syscall package lacks; the filter itself is seccomp_general_linux.go.
// AUDIT_ARCH_X86_64 = EM_X86_64 | __AUDIT_ARCH_64BIT | __AUDIT_ARCH_LE (linux/audit.h).
const (
	sysSeccomp   = 317
	sysGetrandom = 318
	auditArch    = 0xC000003E
)
