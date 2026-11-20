//go:build nmbprobe

package routerd

import (
	"syscall"
	"testing"

	"nmb/internal/sandbox"
)

// The build with the tag nmbprobe (the trace helper's; never a product build): RunUnfiltered
// runs the daemon body without the proof and writes the state it was given into the
// sandbox_state line, so the helper's lines say what it ran under. Run by
// router:seccomp-trace, natively and under qemu-mips-static.
func TestProbeRunsTheBodyUnfiltered(t *testing.T) {
	b := newBed(t)
	d := b.deps()
	d.sandbox = ""
	done := make(chan int, 1)
	go func() { done <- RunUnfiltered(sandbox.Unsupported, d) }()
	if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
		t.Fatal(err)
	}
	b.waitCount(lastStartLine, 1)
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if state := values(t, lineOf(t, b.lines(), "sandbox_state"))["state"]; state != "unsupported" {
		t.Fatalf("sandbox_state says %v", state)
	}
}
