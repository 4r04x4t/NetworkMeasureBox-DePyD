//go:build !router

package oonisvc

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"nmb/internal/ooni"
)

// TestHarnessUnit runs under nmb-ooni.service's own sandbox (tools/unit-harness.sh, as user
// nmb-ooni or a dynamic user): the pinned program of this machine is fetched from OONI's
// release over verified TLS into a private folder, its SHA-256 is the pinned one, and a changed
// copy is refused. Skipped outside the harness (it reaches the network).
func TestHarnessUnit(t *testing.T) {
	if os.Getenv("NMB_UNIT_HARNESS") == "" {
		t.Skip("only under tools/unit-harness.sh")
	}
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
