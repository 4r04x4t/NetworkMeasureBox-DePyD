//go:build linux

package sandbox

import (
	"syscall"
	"testing"
)

// Second check of RT-1043b1, finding 1 (the kernel part): without a filter the self-check call
// (execve with a null path) is answered EFAULT and starts nothing, natively on the PC and
// under qemu-mips-static, where this test runs big-endian. So a genuine-looking proof in a
// process without the filter is refused by Check: ErrNotEnforced. With the filter on the
// answer is EPERM: TestRealKernel (amd64, a real filter) and, for the router's own list,
// TestMipsSelfCheckCallRefused (the generated program, interpreted). On the mips kernel itself
// it is the guest step system:daemon-start of sub-package b3; it has not run there.
func TestSelfCheckWithoutAFilter(t *testing.T) {
	if e := (realKernel{}).refusedCall(); e != syscall.EFAULT {
		t.Fatalf("execve(NULL) without a filter gave %v (%d), want EFAULT", e, int(e))
	}
	if err := (Proof{state: Installed}).Check(); err == nil || err.Error() != "sandbox installed: seccomp filter not enforced" {
		t.Fatalf("Check of a proof in a process without the filter: %v", err)
	}
}
