//go:build !router && (amd64 || arm64 || arm)

package login

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"nmb/internal/sandbox"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// noSeccompLine is what the child prints where the filter cannot be installed.
const noSeccompLine = "own-write child: no seccomp here"

// TestSeccompAllowsOwnWrite (package S-01h, brief D1): under the general build's own filter
// (sandbox.Install(sandbox.On), the allow list unchanged) the daemon can write its own login file the way
// sys.credentials does (WriteOwn: O_EXCL create, fchmod, write, fsync, rename, folder
// fsync), read it back with ReadFile, and remove it (unlinkat).
func TestSeccompAllowsOwnWrite(t *testing.T) {
	res := host.ReExec(t, "own-write", ownWriteChild)
	if host.InChild() {
		return
	}
	out := string(res.Stdout)
	if strings.Contains(out, noSeccompLine) {
		if runtime.GOARCH == "amd64" {
			t.Fatalf("the filter could not be installed on amd64:\n%s", out)
		}
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonModuleNotLoaded,
			"no seccomp for "+runtime.GOARCH+" on this kernel or emulator (QEMU user mode has none)")
	}
	if res.Err != nil || res.ExitCode != 0 || !strings.Contains(out, "own write ok") {
		t.Fatalf("child rc %d %v\n%s\n%s", res.ExitCode, res.Err, res.Stdout, res.Stderr)
	}
}

func ownWriteChild(t testing.TB) {
	dir, err := os.MkdirTemp("", "nmb-own-write-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "web-login")
	if err := os.WriteFile(path+".new", []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := sandbox.Install(sandbox.On)
	if out.State() == sandbox.Unsupported {
		fmt.Printf("%s (state %s)\n", noSeccompLine, out.State())
		return
	}
	if _, err := sandbox.Require(out); err != nil {
		t.Fatalf("Install(On): state %s, %v", out.State(), err)
	}
	h, err := NewHash([]byte("a brand new password"), Iterations, func(p []byte) error {
		for i := range p {
			p[i] = byte(i)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteOwn(path, h.Format()); err != nil {
		t.Fatalf("WriteOwn under the filter: %v", err)
	}
	own := Owner{UID: os.Getuid(), GID: os.Getgid()}
	if _, _, err := ReadFile(path, own); err != nil {
		t.Fatalf("ReadFile under the filter: %v", err)
	}
	if err := RemoveFile(path); err != nil {
		t.Fatalf("RemoveFile under the filter: %v", err)
	}
	fmt.Println("own write ok")
}
