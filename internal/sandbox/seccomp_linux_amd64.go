package sandbox

// linux/amd64: mechanism only, no allow list (filter off outside the router profile, A3-R11).
// AUDIT_ARCH_X86_64 = EM_X86_64 | 64BIT | LE.
const (
	sysSeccomp = 317
	auditArch  = 0xC000003E
)

// filterSpec: no list for this target, so Install reports Unsupported.
func filterSpec() spec { return spec{} }
