package routerd

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/ipc"
	"nmb/internal/netx"
	"nmb/internal/speed/iperf3"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// iperf3Path is the system's upstream iperf3 3.16, the partner of the end-to-end run (test only,
// docs/DEPENDENCIES.md row B12, as M-09a's interop test).
const iperf3Path = "/usr/bin/iperf3"

// M04A-R1, R3, R7, R8 end to end: in a bed of its own, the daemon body with the real runner, the
// iPerf3 engine with the router's limits, the direct dialer and the kernel's link files runs its
// first scheduled cycle against an iperf3 3.16 server on the far end of a veth cable; the row is
// ok with a download rate, nmbd --results prints it, and its bytes are counted on the link of
// the default route, at least what the cable's counters moved.
func TestScheduledRunEndToEnd(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(nb *netns.Bed) {
		t, ok := nb.T().(*testing.T)
		if !ok {
			nb.T().Fatal("the bed's test is not a *testing.T")
		}
		if _, err := os.Stat(iperf3Path); err != nil {
			tier.NotRun(t, tier.TierNetns, "-", tier.ReasonHostToolMissing, iperf3Path+" not installed (the partner)")
			return
		}
		box, srv, srvAddr := e2eCable(nb)
		src := routeSnapshot(t) // before the partner's node is entered (round 2 minor 1)
		port := 20000 + int(os.Getpid()%30000)
		served := make(chan string, 1)
		go func() {
			res := srv.Exec(iperf3Path, "-s", "-1", "-B", srvAddr.String(), "-p", strconv.Itoa(port), "--idle-timeout", "60")
			served <- string(res.Output)
		}()
		before := nb.Counters(box, "wan0")
		b := e2eBed(t, srvAddr, port, src)
		done := b.launch(b.deps())
		b.waitCount(lastStartLine, 1)
		var line string
		b.eventually("the scheduled row", func() bool {
			_, out, _ := runResults(t, b)
			line = strings.TrimSpace(out)
			return line != ""
		})
		var row speedstore.Row
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("row %q: %v", line, err)
		}
		t.Logf("row: %s", line)
		if row.Status != "ok" || row.Trigger != "schedule" || row.DownBps == nil || *row.DownBps <= 0 || row.UpBps != nil {
			t.Errorf("row %+v", row)
		}
		after := nb.Counters(box, "wan0")
		moved := int64(after.RxBytes+after.TxBytes) - int64(before.RxBytes+before.TxBytes) // #nosec G115 -- counters of a test cable
		usage := b.usage(t)
		if len(usage.Links) != 1 || usage.Links[0].Link != "wan0" || usage.Links[0].DayBytes < *row.BytesDown || usage.Links[0].DayBytes > moved+1<<20 {
			t.Errorf("usage %+v, the cable moved %d", usage, moved)
		}
		if !strings.Contains(str(row.RawJSON), `"counter":"ok"`) {
			t.Errorf("raw %s", str(row.RawJSON))
		}
		if b.stop(done, syscall.SIGTERM) != ExitOK {
			t.Fatal("unclean stop")
		}
		t.Logf("partner: %d bytes of output", len(<-served))
	})
}

// e2eCable is the box's wan0 and the server's eth0 on one /24, the box's default route via it.
func e2eCable(nb *netns.Bed) (box, srv *netns.Node, srvAddr netip.Addr) {
	box, srv = nb.Main(), nb.Node("srv")
	nb.Cable(box, "wan0", srv, "eth0")
	boxAddr, srvAddr := reserved.IPv4(reserved.BlockBoxWAN, 1), reserved.IPv4(reserved.BlockBoxWAN, 2)
	nb.Addr(box, "wan0", netip.PrefixFrom(boxAddr, 24))
	nb.Addr(srv, "eth0", netip.PrefixFrom(srvAddr, 24))
	nb.Route(box, netip.MustParsePrefix("0.0.0.0/0"), srvAddr)
	return box, srv, srvAddr
}

// routeSnapshot copies the box's route tables into files of the test and points the sources at
// them (round 2 minor 1). /proc/self/net names the network namespace of the process's leader
// thread, and the bed enters the partner's node on a locked thread to start iperf3 there: a read
// of the live file at that moment saw the partner's table and no default route (link_missing).
// The box's routes do not change during the test, so a copy taken before is the box's table.
func routeSnapshot(t *testing.T) netx.Sources {
	t.Helper()
	src := netx.SystemSources()
	dir := t.TempDir()
	for _, f := range []*string{&src.Route, &src.Route6} {
		data, err := os.ReadFile(*f)
		if err != nil {
			t.Fatal(err)
		}
		*f = filepath.Join(dir, filepath.Base(*f))
		if err := os.WriteFile(*f, data, 0o600); err != nil { // #nosec G703 -- a file of the test's own temporary folder
			t.Fatal(err)
		}
	}
	return src
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// e2eBed is a bed with the real clock (the partner is a real program), settings naming the
// server, and the runner as the router profile wires it but for the first delay.
func e2eBed(t *testing.T, srv netip.Addr, port int, src netx.Sources) *bed {
	t.Helper()
	b := speedBed(t, 0, false)
	b.clock = clock.New(nil, nil)
	dir := filepath.Join(t.TempDir(), "conf")
	mkdirMode(t, dir, 0o755)
	conf := "[iperf]\ntarget_host = " + srv.String() + "\ntarget_port = " + strconv.Itoa(port) +
		"\nduration = 3\nparallel = 2\nauto_direction = download\nautomated_enabled = true\n"
	writeFile(t, filepath.Join(dir, speedconf.FileName), conf, 0o644)
	b.speed.Config = func() speedconf.Settings { return speedconf.Read(speedconf.Source{Folder: dir, Owner: b.uid}) }
	e, err := iperf3.New(iperf3.Deps{Random: kernrand.Read, Version: "NetworkMeasureBox"}, iperf3.RouterLimits())
	if err != nil {
		t.Fatal(err)
	}
	b.speed.Run = RunDeps{Engine: e, EngineVersion: iperf3.EngineVersion, Dial: netx.Dialer{}.DialDirect,
		Links: runner.SysLinks{Src: src}, FirstDelay: 3 * time.Second, // the partner listens within it
		line: lineUp} // the bed has no probe
	return b
}

// usage is the counters as speed.results answers them.
func (b *bed) usage(t *testing.T) speedstore.Usage {
	t.Helper()
	dir, err := b.folder().handles()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	cl, err := ipc.Dial(t.Context(), b.clk, ipc.ComponentTarget(dir, b.uid), []ipc.Spec{{Name: speedstore.VerbResults}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	var p speedstore.Page
	if err := cl.Call(t.Context(), speedstore.VerbResults, speedstore.Args{Limit: 1}, &p); err != nil {
		t.Fatal(err)
	}
	return p.Usage
}
