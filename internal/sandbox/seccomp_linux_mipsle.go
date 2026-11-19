package sandbox

// linux/mipsle: no allow list (the router is big-endian); the mechanism is compiled only.
// AUDIT_ARCH_MIPSEL = EM_MIPS | __AUDIT_ARCH_LE.
const (
	sysSeccomp = 4352
	auditArch  = 0x40000008
)

func allowList() []uint32 { return nil }
