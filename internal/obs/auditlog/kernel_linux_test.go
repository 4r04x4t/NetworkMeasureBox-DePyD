//go:build (amd64 || arm64 || arm) && !race

package auditlog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/sandbox"
	"nmb/internal/testbed/host"
)

// The chain under the shipped unit (package LOGFIX item 1): nmbd runs with UMask=0077 and its
// own seccomp filter, which has no mkdirat; the unit's StateDirectory= nmbd/audit makes the
// folder 0700 before the start. The child installs the real filter and opens the chain the
// way nmbd does. Before the fix Open asked for the folder with mkdir first, and the filter
// refused that call even though the folder was there (audit_open_failed on every box).

const (
	auditChildOK    = "audit child ok"
	auditChildNoSec = "audit child: no seccomp here"
	envAuditDir     = "NMB_AUDIT_TEST_DIR"
)

func TestOpenUnderTheShippedFilter(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audit")
	if !host.InChild() {
		if err := os.Mkdir(dir, dirMode); err != nil { // what systemd's StateDirectory= does
			t.Fatal(err)
		}
	}
	res := host.ReExec(t, "audit-filter", auditChild, host.WithEnv(envAuditDir+"="+dir))
	if host.InChild() {
		return
	}
	out := string(res.Stdout)
	if strings.Contains(out, auditChildNoSec) {
		if runtime.GOARCH == "amd64" {
			t.Fatalf("no seccomp on amd64:\n%s", out)
		}
		t.Skip("no seccomp on this kernel or emulator")
	}
	if res.ExitCode != 0 || !strings.Contains(out, auditChildOK) {
		t.Fatalf("child rc %d %v\n%s\n%s", res.ExitCode, res.Err, res.Stdout, res.Stderr)
	}
}

func auditChild(t testing.TB) {
	syscall.Umask(0o077)
	dir := os.Getenv(envAuditDir)
	if sandbox.Install(sandbox.On).State() == sandbox.Unsupported {
		fmt.Println(auditChildNoSec)
		return
	}
	l, err := Open(dir, Deps{Clock: newClock()})
	if err != nil {
		t.Fatalf("Open under the filter: %v", err)
	}
	if _, err := l.Append(Entry{Actor: KindBox, ActorKind: KindBox, Action: ActionCheck}, false); err != nil {
		t.Fatalf("Append under the filter: %v", err)
	}
	_ = l.Close()
	// a missing folder is the unit's fault, named as such, not "io"
	if _, err := Open(filepath.Join(dir, "missing"), Deps{Clock: newClock()}); !errors.Is(err, ErrFolder) {
		t.Fatalf("missing folder: %v, want ErrFolder", err)
	}
	fmt.Println(auditChildOK)
}
