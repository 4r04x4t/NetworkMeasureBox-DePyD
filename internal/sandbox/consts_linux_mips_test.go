package sandbox

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// A3-R09: the o32 constants: Go's own SYS_PRCTL, the kernel table, AUDIT_ARCH_MIPS.
func TestMipsConstants(t *testing.T) {
	if syscall.SYS_PRCTL != 4192 || prSetNoNewPrivs != 38 {
		t.Fatalf("prctl %d", syscall.SYS_PRCTL)
	}
	if sysSeccomp != 4352 || auditArch != 8 {
		t.Fatalf("seccomp %d arch %d", sysSeccomp, auditArch)
	}
	f, err := os.Open(sysnumFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tbl := map[string]uint64{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if a, b, ok := strings.Cut(sc.Text(), "\t"); ok && !strings.HasPrefix(a, "#") {
			tbl[a], _ = strconv.ParseUint(b, 10, 32)
		}
	}
	want := map[string]uint64{"seccomp": sysSeccomp, "prctl": syscall.SYS_PRCTL, "read": syscall.SYS_READ,
		"write": syscall.SYS_WRITE, "ptrace": syscall.SYS_PTRACE, "execve": syscall.SYS_EXECVE, "exit_group": syscall.SYS_EXIT_GROUP}
	for n, v := range want {
		if tbl[n] != v {
			t.Errorf("%s: table %d, want %d", n, tbl[n], v)
		}
	}
}

// The filter never allows what brief 4.2 names as denied, and allows the runtime basics.
func TestMipsListContent(t *testing.T) {
	in := map[uint32]bool{}
	for _, n := range allowList() {
		in[n] = true
	}
	for _, n := range []uint32{syscall.SYS_EXECVE, syscall.SYS_MOUNT, syscall.SYS_PTRACE, syscall.SYS_CHROOT,
		syscall.SYS_SETUID, syscall.SYS_CHMOD, syscall.SYS_CHOWN, syscall.SYS_FCHMOD, syscall.SYS_FCHOWN, sysSeccomp} {
		if in[uint32(n)] {
			t.Errorf("%d is allowed", n)
		}
	}
	for _, n := range []uint32{syscall.SYS_MMAP, syscall.SYS_CLONE, syscall.SYS_FUTEX, syscall.SYS_KILL, syscall.SYS_TGKILL, syscall.SYS_RT_SIGRETURN} {
		if !in[uint32(n)] {
			t.Errorf("%d is not allowed", n)
		}
	}
}

const sysnumFile = "sysnum_linux_mips.txt"
