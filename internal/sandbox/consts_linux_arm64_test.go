package sandbox

import (
	"syscall"
	"testing"
)

// A3-R09 (arm64): Go's frozen syscall package has SYS_SECCOMP here.
func TestArm64Constants(t *testing.T) {
	if sysSeccomp != syscall.SYS_SECCOMP || auditArch != 0xC00000B7 {
		t.Fatalf("seccomp %d, syscall %d, arch %#x", sysSeccomp, syscall.SYS_SECCOMP, auditArch)
	}
}
