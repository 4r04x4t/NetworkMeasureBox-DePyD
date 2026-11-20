package sandbox

// linux/arm64: mechanism only, no allow list. AUDIT_ARCH_AARCH64 = EM_AARCH64 | 64BIT | LE.
const (
	sysSeccomp = 277
	auditArch  = 0xC00000B7
)

// filterSpec: no list for this target, so Install reports Unsupported.
func filterSpec() spec { return spec{} }
