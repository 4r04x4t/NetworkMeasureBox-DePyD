package routerd

import (
	"nmb/internal/testbed/tier"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/config/speedconf"
	"nmb/internal/web/lite"
)

// Verifier's test of fix round 3 of package RT-WEB-2 (verify/RT-WEB-2 at 79a9ac7), adopted as a passing check.

// R2-4: what a web request allocates when whoever can write the stick planted the worst
// override: the largest size the store takes in one line, another one at every request (so that
// each is parsed), one over the size, and a megabyte. No input of a session reaches root's file,
// so the stick's file is the only parse a request can be made to pay for.
func TestVerifyR3HostileOverrideAllocation(t *testing.T) {
	if raceEnabled {
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonNotProductBuild, "race detector: it changes what is allocated")
	}
	b := newActBed(t, actRootConf)
	b.read()
	path := filepath.Join(b.stick, speedconf.OverrideFile)
	plant := func(text string) {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	line := func(c string, n int) string {
		return "[iperf]\ntarget_host = " + strings.Repeat(c, n-len("[iperf]\ntarget_host = "))
	}
	worst := uint64(0)
	for i, text := range []string{
		line("a", speedconf.MaxOverrideBytes), line("b", speedconf.MaxOverrideBytes), strings.Repeat("x", speedconf.MaxOverrideBytes),
		strings.Repeat("[iperf]\n", speedconf.MaxOverrideBytes/8), strings.Repeat("a=1\n", speedconf.MaxOverrideBytes/4),
		"[iperf]\n" + strings.Repeat("duration = 9\n", 78), line("c", speedconf.MaxOverrideBytes+1), strings.Repeat("y", 1<<20),
		"[iperf]\n" + strings.Repeat("port=1\n", 145), "[iperf]\n" + strings.Repeat("x=1\n", 254), "[iperf]\n" + strings.Repeat("x\n", 508),
		"[iperf]\nport=1\n" + strings.Repeat(" 1\n", 336), strings.Repeat("[a]\n", 256), "[iperf]\n" + strings.Repeat("=\n", 508),
		"[iperf]\nduration = 9\n",
	} {
		plant(text)
		b.clk.Advance(askWindow)
		n := allocBytes(func() { b.a.as(uint64(i+1), lite.ActionSettings) }) // #nosec G115 -- small test values; a Linux uid fits uint32
		s := b.read()
		t.Logf("override of %d B (%.24q...): one GET allocates %d B; override %s %s", len(text), text, n, s.Override.State, s.Override.Code)
		worst = max(worst, n)
	}
	if worst > heapBound() {
		t.Errorf("a planted override makes one GET allocate %d bytes, the bound is %d", worst, heapBound())
	}
}
