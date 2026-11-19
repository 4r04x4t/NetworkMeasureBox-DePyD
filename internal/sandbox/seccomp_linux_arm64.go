package sandbox

// linux/arm64: mechanism only, no allow list. AUDIT_ARCH_AARCH64 = EM_AARCH64 | 64BIT | LE.
const (
	sysSeccomp = 277
	auditArch  = 0xC00000B7
)

func allowList() []uint32 { return nil }
