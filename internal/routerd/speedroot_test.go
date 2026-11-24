package routerd

import (
	"strings"
	"syscall"
	"testing"
	"time"
)

// Adopted from the independent check (round 2, minor 5): the runner's verbs refuse a caller that is not the root component (the daemon's own uid).
func TestVerifySpeedVerbsOnlyForRoot(t *testing.T) {
	b := runBed(t, confOneServer, &stubEngine{}, time.Hour)
	d := b.deps()
	d.Peers = PeerTable{b.uid: Component}
	done := b.launch(d)
	b.waitCount(lastStartLine, 1)
	for _, cancel := range []bool{false, true} {
		code, out, errOut := runCLI(t, b, cancel)
		t.Logf("cancel=%v exit %d out %q err %q", cancel, code, out, errOut)
		if code != ExitFailure || out != "" || strings.Contains(out, "job") {
			t.Errorf("a non-root caller was served: cancel=%v exit %d out %q", cancel, code, out)
		}
	}
	if _, rows, _ := runResults(t, b); rows != "" {
		t.Errorf("rows %q", rows)
	}
	b.stop(done, syscall.SIGTERM)
}
