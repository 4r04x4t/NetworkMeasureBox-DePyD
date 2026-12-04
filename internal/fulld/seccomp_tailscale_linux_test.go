//go:build (amd64 || arm64 || arm) && !router

package fulld

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"nmb/internal/sandbox"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// TestSeccompTailscale (package N-15g): under the general build's own filter the LocalAPI is
// read over a Unix socket (socket AF_UNIX, connect, write, read) and the summary is whole. The
// fake LocalAPI runs in the parent, outside the filter.
func TestSeccompTailscale(t *testing.T) {
	if raceOn {
		t.Skip("not under -race: the race detector's own system calls are not the product's")
	}
	var opts []host.Option
	if !host.InChild() {
		opts = append(opts, host.WithEnv("NMB_TS_SOCKET="+serveLocalAPI(t, tsStatus)))
	}
	res := host.ReExec(t, "tailscale", tailscaleChild, opts...)
	if host.InChild() {
		return
	}
	out := string(res.Stdout)
	if strings.Contains(out, noFilterLine) {
		if runtime.GOARCH == "amd64" {
			t.Fatalf("the filter could not be installed on amd64:\n%s", out)
		}
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonModuleNotLoaded, "no seccomp for "+runtime.GOARCH+" here")
	}
	if res.Err != nil || res.ExitCode != 0 || !strings.Contains(out, "tailscale: running ipv4=100.101.102.103") {
		t.Fatalf("child rc %d %v\n%s\n%s", res.ExitCode, res.Err, res.Stdout, res.Stderr)
	}
}

func tailscaleChild(t testing.TB) {
	path := os.Getenv("NMB_TS_SOCKET")
	st := sandbox.Install(sandbox.On)
	if st.State() == sandbox.Unsupported {
		fmt.Printf("%s (state %s)\n", noFilterLine, st.State())
		return
	}
	if _, err := sandbox.Require(st); err != nil {
		t.Fatalf("Install(On): state %s, %v", st.State(), err)
	}
	fmt.Print(readTailscale(path, fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), false).line())
}
