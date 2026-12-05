package sandbox

import "syscall"

// linux/amd64 (package P-10a-1): the numbers of arch/x86/entry/syscalls/syscall_64.tbl that Go's
// frozen syscall package lacks; the filter itself is seccomp_general_linux.go.
// AUDIT_ARCH_X86_64 = EM_X86_64 | __AUDIT_ARCH_64BIT | __AUDIT_ARCH_LE (linux/audit.h).
const (
	sysSeccomp   = 317
	sysGetrandom = 318
	auditArch    = 0xC000003E
)

// f2fsGetFeatures is F2FS_IOC_GET_FEATURES (_IOR(0xf5, 12, u32)), the one ioctl of the history
// database's VFS (ncruces go-sqlite3 vfs/os_f2fs_linux.go, package S-02x): it asks once per
// opened file whether the file system offers atomic writes; on any other file system the kernel
// answers ENOTTY and SQLite goes on without them.
const f2fsGetFeatures = 0x8004f50c

// archRules: ioctl with exactly F2FS_IOC_GET_FEATURES as its request (argument 1), nothing else.
func archRules() []flagRule { return []flagRule{exactRule(syscall.SYS_IOCTL, 1, f2fsGetFeatures)} }
