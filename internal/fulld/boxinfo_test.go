//go:build !router

package fulld

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"nmb/internal/clock"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/web/api/boxinfo"
)

func TestBoxServiceStates(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got := (Places{ServiceSockets: true}).socketState(clock.New(nil, nil), sock)(ctx); got != stateRunning {
		t.Errorf("listening socket: %s", got)
	}
	_ = ln.Close()
	if got := (Places{ServiceSockets: true}).socketState(clock.New(nil, nil), filepath.Join(dir, "none.sock"))(ctx); got != stateStopped {
		t.Errorf("missing socket: %s", got)
	}
	if got := dirState(dir)(ctx); got != stateRunning {
		t.Errorf("run folder there: %s", got)
	}
	if got := dirState(filepath.Join(dir, "gone"))(ctx); got != stateStopped {
		t.Errorf("run folder gone: %s", got)
	}
	names := []string{}
	for _, s := range (Places{StateRoot: dir}).productServices(clock.New(nil, nil)) {
		names = append(names, s.name)
	}
	if strings.Join(names, ",") != "nmbd,netd,adblock,wg,bot,ookla,update" {
		t.Errorf("services %v", names)
	}
}

func TestBoxGather(t *testing.T) {
	root := t.TempDir()
	put := func(rel, text string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { // #nosec G301 -- the mode the code under test expects of a fixture
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
			t.Fatal(err)
		}
	}
	put("proc/sys/kernel/hostname", "pc-box\n")
	put("run/lan.json", `{"link":"br-lan","addr":"192.168.50.1/24"}`)
	if err := os.MkdirAll(filepath.Join(root, "state", folderName), 0o700); err != nil {
		t.Fatal(err)
	}
	clk := tclock.New(time.Unix(1_800_000_000, 0), time.UTC)
	g := &boxGatherer{p: Places{StateRoot: filepath.Join(root, "state")}, files: boxinfo.Files{Proc: filepath.Join(root, "proc"),
		Sys: filepath.Join(root, "sys"), Etc: filepath.Join(root, "etc")}, started: clk.Wall(), clk: clk, links: fakeLinks,
		lanFile:  filepath.Join(root, "run/lan.json"),
		services: []serviceCheck{{name: "x", state: func(context.Context) string { return "stopped" }}},
		build: func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "fedcba9876543210"}, {Key: "vcs.time", Value: "2026-12-01T10:00:00Z"}}}, true
		}}
	clk.Advance(90 * time.Second)
	in := g.Gather(context.Background())
	checkGatherFacts(t, in)
	got := []string{}
	for _, a := range in.Addresses {
		got = append(got, a.Role+" "+a.Link+" "+a.Addr)
	}
	want := "lan br-lan 192.168.50.1/24|other eth0 10.0.0.5/24|tailscale tailscale0 100.64.1.2/32"
	if strings.Join(got, "|") != want {
		t.Errorf("addresses\n got %s\nwant %s", strings.Join(got, "|"), want)
	}
	if strings.Contains(strings.Join(got, " "), "aa:bb") {
		t.Error("a MAC address is shown")
	}
}

// checkGatherFacts: the name, the build, the uptime, the disk and the services.
func checkGatherFacts(t *testing.T, in boxinfo.Info) {
	t.Helper()
	if in.Name != "pc-box" || in.Hostname != "pc-box" {
		t.Errorf("name %q hostname %q: the hostname is the name without one set", in.Name, in.Hostname)
	}
	if in.NmbdUptimeS != 90 || in.Commit != "fedcba987654" || in.Version != "" || in.CommitTS == nil || *in.CommitTS != 1_796_119_200 {
		t.Errorf("build or uptime: %+v", in)
	}
	if in.Disk == nil || len(in.Services) != 1 || in.Services[0].State != "stopped" {
		t.Errorf("disk or services: %+v", in)
	}
}

// fakeLinks are the box's links: loopback, the LAN bridge, an uplink with a MAC entry and the
// tailnet.
func fakeLinks() ([]linkAddrs, error) {
	mac, _ := net.ParseMAC("02:00:00:aa:bb:cc")
	ipn := func(s string) net.Addr { ip, n, _ := net.ParseCIDR(s); n.IP = ip; return n }
	return []linkAddrs{
		{name: "lo", addrs: []net.Addr{ipn("127.0.0.1/8")}},
		{name: "br-lan", addrs: []net.Addr{ipn("192.168.50.1/24"), ipn("fe80::1/64")}},
		{name: "eth0", addrs: []net.Addr{ipn("10.0.0.5/24"), &net.IPAddr{IP: net.IP(mac)}}},
		{name: "tailscale0", addrs: []net.Addr{ipn("100.64.1.2/32")}},
	}, nil
}

// LOGFIX item 2: Places of a test (ServiceSockets off) never dial a service's socket. Before,
// TestServicesDiag dialed the real /run sockets, and on an installed box (the Pi, the laptop)
// each test run was logged by netd, adblock, wg and ookla as a refused peer.
func TestTestPlacesDialNoServiceSocket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if got := (Places{}).socketState(clock.New(nil, nil), sock)(context.Background()); got != stateStopped {
		t.Fatalf("test places dialed the socket: %s", got)
	}
	if !System().ServiceSockets {
		t.Fatal("the product's places must check the services")
	}
}
