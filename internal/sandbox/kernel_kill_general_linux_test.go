//go:build amd64 || arm64 || arm

package sandbox

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"nmb/internal/sandbox/foreignabi"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// The lines of the kill child.
const (
	killInstalledLine = "kill child: filter installed"
	killSurvivedLine  = "kill child: survived the foreign call"
)

// Package P-10a-1, fix round 2 (finding F3-no-real-kernel-arch-kill-test): on a real kernel, a
// call through another ABI than the process's own ends the whole process under the general
// build's filter (the filter's one kill: SECCOMP_RET_KILL_PROCESS on an arch mismatch), it is
// not answered. On amd64 the call is i386 getpid through "int $0x80" (AUDIT_ARCH_I386); the
// child must end by a signal (exit code -1 of host.Result) and must never print the line after
// the call. Without the filter the same call returns (getpid answers), which the second child
// shows, so the test cannot pass on a call that ends the process for another reason.
//
// arm64 and arm programs have no foreign entry (package foreignabi): recorded as not run there,
// and the kill stays tested on the interpreted filter (TestGeneralOtherABIs). On amd64, which
// the gate runs on real kernels only, a kernel without seccomp is a failure.
func TestGeneralForeignABIKillsOnTheKernel(t *testing.T) {
	if !foreignabi.Available {
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonModuleNotLoaded,
			"no foreign system call entry a "+runtime.GOARCH+" program can reach")
		return
	}
	plain := host.ReExec(t, "foreign-abi-plain", func(testing.TB) { foreignCall(false) })
	filtered := host.ReExec(t, "foreign-abi-filtered", func(testing.TB) { foreignCall(true) })
	if host.InChild() {
		return
	}
	if plain.ExitCode != 0 || !strings.Contains(string(plain.Stdout), killSurvivedLine) {
		t.Fatalf("without the filter the foreign call must return: rc %d %v\n%s\n%s", plain.ExitCode, plain.Err, plain.Stdout, plain.Stderr)
	}
	out := string(filtered.Stdout)
	if strings.Contains(out, noSeccompLine) {
		t.Fatalf("the filter could not be installed on %s:\n%s", runtime.GOARCH, out)
	}
	if !strings.Contains(out, killInstalledLine) || strings.Contains(out, killSurvivedLine) || filtered.ExitCode != -1 || filtered.Err != nil {
		t.Fatalf("under the filter the foreign call must end the process by a signal: rc %d %v\n%s\n%s",
			filtered.ExitCode, filtered.Err, filtered.Stdout, filtered.Stderr)
	}
}

// foreignCall is the child: with filter, Install(On) first; then the foreign call. Output goes
// straight to the descriptor, so a line printed before the kill is not lost in a buffer.
func foreignCall(filter bool) {
	if filter {
		if out := Install(On); out.State() != Installed {
			_, _ = fmt.Fprintln(os.Stdout, noSeccompLine, out.State())
			os.Exit(0)
		}
		_, _ = fmt.Fprintln(os.Stdout, killInstalledLine)
	}
	r := foreignabi.Int80(foreignabi.I386Getpid)
	_, _ = fmt.Fprintln(os.Stdout, killSurvivedLine, int64(r)) // #nosec G115 -- small test values; a Linux uid fits uint32
	os.Exit(0)
}
