//go:build amd64 || arm64 || arm

package fulld

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/api/boxinfo"
	"nmb/internal/web/api/events"
	"nmb/internal/web/gui"
	"nmb/internal/web/login"
	"nmb/internal/web/ui"
)

// noFilterLine is what the child prints where the filter cannot be installed.
const noFilterLine = "general web child: no seccomp here"

// TestSeccompGeneralWeb (package S-02w): under the general build's own filter
// (sandbox.Install(sandbox.On), the lists as committed) the kernel's address table is read
// (net.Interfaces over NETLINK_ROUTE: socket, bind, sendto, getsockname, recvfrom) and the
// general web server is made, serves a loopback port, answers its health and the factory login,
// and closes. Without the NETLINK_ROUTE form of socketRule or recvfrom in the allow list the
// table is empty (EPERM) and the test fails.
func TestSeccompGeneralWeb(t *testing.T) {
	if raceOn {
		// the race detector's runtime makes calls of its own (and threads through its own
		// allocator) that the product never makes: its child would test the detector, not nmbd
		t.Skip("not under -race: the race detector's own system calls are not the product's")
	}
	res := host.ReExec(t, "general-web", generalWebChild)
	if host.InChild() {
		return
	}
	out := string(res.Stdout)
	if strings.Contains(out, noFilterLine) {
		if runtime.GOARCH == "amd64" {
			t.Fatalf("the filter could not be installed on amd64:\n%s", out)
		}
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonModuleNotLoaded,
			"no seccomp for "+runtime.GOARCH+" on this kernel or emulator (QEMU user mode has none)")
	}
	if res.Err != nil || res.ExitCode != 0 || !strings.Contains(out, "general web ok") {
		t.Fatalf("child rc %d %v\n%s\n%s", res.ExitCode, res.Err, res.Stdout, res.Stderr)
	}
}

func generalWebChild(t testing.TB) {
	dir, err := os.MkdirTemp("", "nmb-general-web-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	u, err := gui.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, folderName), 0o700); err != nil { // the data folder of boxUnderFilter
		t.Fatal(err)
	}
	st := sandbox.Install(sandbox.On)
	if st.State() == sandbox.Unsupported {
		fmt.Printf("%s (state %s)\n", noFilterLine, st.State())
		return
	}
	if _, err := sandbox.Require(st); err != nil {
		t.Fatalf("Install(On): state %s, %v", st.State(), err)
	}
	m, err := kernelAddrs()
	if err != nil || len(m[netip.MustParseAddr("127.0.0.1")]) == 0 {
		t.Fatalf("the kernel's address table under the filter: %v, %v (no loopback)", m, err)
	}
	srv := webUnderFilter(t, dir, u)
	defer srv.Close()
	boxUnderFilter(t, dir)
	fmt.Println("general web ok")
}

// webUnderFilter makes the general server, serves it on a loopback port and asks it twice.
func webUnderFilter(t testing.TB, dir string, u *ui.UI) routerd.GeneralServer {
	own := login.Owner{UID: os.Getuid(), GID: os.Getgid()}
	clk := clock.New(nil, nil)
	gl, err := login.NewGeneral(login.GeneralConfig{Config: login.Config{Clock: clk, Path: filepath.Join(dir, "root-login"), Owner: own,
		Random: kernrand.Read}, OwnPath: filepath.Join(dir, "own-login"), OwnOwner: own})
	if err != nil {
		t.Fatal(err)
	}
	g := &generalWeb{login: gl, addrs: kernelAddrs, events: events.NewFileSource()}
	parts := routerd.GeneralParts{Clock: clk, UI: u, Record: func() ([]byte, error) { return []byte(`{"state":"ok"}`), nil }, Notice: func(string) {}}
	srv, err := g.build(parts)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	base := "http://" + ln.Addr().String()
	ask(t, http.MethodGet, base+"/api/health", "", http.StatusOK)
	ask(t, http.MethodPost, base+"/api/auth/login", `{"username":"admin","password":"admin"}`, http.StatusOK)
	return srv
}

func ask(t testing.TB, method, url, body string, want int) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s under the filter: %v", method, url, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("%s %s under the filter: %d, want %d", method, url, resp.StatusCode, want)
	}
}

// boxUnderFilter gathers "This box" (package BOXINFO) under the filter from the machine's own
// /proc, /sys and /etc, a data folder (fstatfs and the walk), the kernel's addresses and the
// services' sockets (absent here: stopped).
func boxUnderFilter(t testing.TB, dir string) {
	clk := clock.New(nil, nil)
	p := Places{StateRoot: dir}
	g := &boxGatherer{p: p, files: boxinfo.System(), started: clk.Wall(), clk: clk, links: kernelLinks,
		lanFile: filepath.Join(dir, "lan.json"), services: p.productServices(), build: debug.ReadBuildInfo}
	in := g.Gather(context.Background())
	if in.Hostname == "" || in.Kernel == "" || in.RAMTotal == nil || in.BoxUptimeS == nil || in.Disk == nil || len(in.Services) != 7 {
		t.Fatalf("box info under the filter: %+v", in)
	}
}
