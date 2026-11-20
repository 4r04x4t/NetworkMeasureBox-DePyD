package sandbox

// linux/arm (EABI): mechanism only, no allow list. AUDIT_ARCH_ARM = EM_ARM | LE.
const (
	sysSeccomp = 383
	auditArch  = 0x40000028
)

// filterSpec: no list for this target, so Install reports Unsupported.
func filterSpec() spec { return spec{} }
