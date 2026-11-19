//go:build !linux || !(mips || mipsle || amd64 || arm64 || arm)

package sandbox

// Every other target: no seccomp; Install reports Unsupported (empty list) and realKernel is
// never reached with these values.
const (
	sysSeccomp = ^uintptr(0)
	auditArch  = 0
)

func allowList() []uint32 { return nil }
