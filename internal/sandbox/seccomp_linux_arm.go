package sandbox

// linux/arm (EABI): mechanism only, no allow list. AUDIT_ARCH_ARM = EM_ARM | LE.
const (
	sysSeccomp = 383
	auditArch  = 0x40000028
)

func allowList() []uint32 { return nil }
