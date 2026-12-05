//go:build !router

package oonisvc

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"nmb/internal/testbed/tier"

	"nmb/internal/clock"
	"nmb/internal/ooni"
)

// TestHarnessUnit runs under nmb-ooni.service's own sandbox (tools/unit-harness.sh, as user
// nmb-ooni or a dynamic user): the pinned program of this machine is fetched from OONI's
// release over verified TLS into a private folder, its SHA-256 is the pinned one, and a changed
// copy is refused. One real short run of web_connectivity on one documentation URL goes through
// the open file (no upload: -n) and its report is read by nmbd's strict parser. Skipped outside
// the harness (it reaches the network).
func TestHarnessUnit(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_UNIT_HARNESS") // tools/unit-harness.sh
	a, ok := ooni.AssetFor(runtime.GOARCH, goarm())
	if !ok {
		t.Fatalf("no program for %s", runtime.GOARCH)
	}
	p := &Program{Dir: t.TempDir(), Asset: a, Get: HTTPGetter(), Logf: func(c string) { t.Log(c) }}
	if !p.Prepare(context.Background()) {
		t.Fatal("prepare refused")
	}
	deadline := time.Now().Add(fetchBound)
	for st, _ := p.State(); st == ProgramFetching && time.Now().Before(deadline); st, _ = p.State() {
		time.Sleep(time.Second)
	}
	if st, fail := p.State(); st != ProgramReady {
		t.Fatalf("state %s failure %s", st, fail)
	}
	realRun(t, p)
	if err := os.Chmod(p.path(), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p.path(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte{0})
	_ = f.Close()
	if st, _ := p.State(); st != ProgramBad {
		t.Fatalf("a changed program is %s", st)
	}
	t.Logf("%s %s fetched and verified", a.Name, ooni.PinnedVersion)
}

func realRun(t *testing.T, p *Program) {
	clk := clock.New(nil, nil)
	reports, home := t.TempDir(), t.TempDir()
	logf, end := ended(t)
	r := &Runner{Program: p, Reports: reports, Home: home, Clock: clk, Start: ExecStarter(home, clk), Logf: logf}
	start := time.Now()
	id, refused := r.Begin(context.Background(), Request{Op: OpRun, Groups: []string{ooni.GroupWebsites}, URL: "https://example.com/"})
	if refused != "" {
		t.Fatal(refused)
	}
	if o := <-end; o != ooni.RunOK {
		t.Fatalf("run %s", o)
	}
	f := ooni.Folder{Path: reports}
	runs, err := f.Runs(1)
	if err != nil || len(runs) != 1 || runs[0].ID != id {
		t.Fatalf("%v %+v", err, runs)
	}
	ms, err := f.Measurements(runs[0])
	if err != nil || len(ms) != 1 || ms[0].Test != "web_connectivity" {
		t.Fatalf("%v %+v", err, ms)
	}
	t.Logf("real run %s in %s: %+v %+v", id, time.Since(start).Round(time.Second), ms[0], ooni.Summarize(ms))
}
