package sandbox

// linux/arm, EABI (package P-10a-1): the numbers of arch/arm/tools/syscall.tbl that Go's frozen
// syscall package lacks; the filter itself is seccomp_general_linux.go.
// AUDIT_ARCH_ARM = EM_ARM | __AUDIT_ARCH_LE (linux/audit.h).
const (
	sysSeccomp   = 383
	sysGetrandom = 384
	auditArch    = 0x40000028
)

// archRules: none on arm; the history database's VFS asks no ioctl there (its F2FS code is
// built for amd64, arm64 and riscv64 only).
func archRules() []flagRule { return nil }
