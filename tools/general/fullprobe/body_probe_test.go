//go:build nmbprobe && !router

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
)

// The build with the tag nmbprobe: a run folder the daemon refuses (not mode 0750) ends the
// helper at once with the daemon's own exit code and its one line; no client is asked, nothing
// is measured and nothing is written below the root. (The run that measures needs the network
// and runs on the machines, not here: docs/cli/nmbd.md, "The full build".)
func TestRefusedRunFolderEndsAtOnce(t *testing.T) {
	root := probeRoot(t)
	if err := os.Chmod(filepath.Join(root, "run", "nmbd"), 0o755); err != nil { // #nosec G302 -- the wrong mode is the test
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	clk := clock.New(nil, nil)
	code := run([]string{"--root", root, "--seconds", "3600"}, &out, &errOut, sandbox.Unsupported, clk, clk.Mono())
	if code != routerd.ExitFailure || !strings.Contains(errOut.String(), "run_dir_refused") {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if got := out.String(); got != "fullprobe: start_ms not reached\n" {
		t.Fatalf("stdout %q", got)
	}
	for _, d := range []string{"run/nmbd", "lib/nmbd", "etc"} {
		left, err := os.ReadDir(filepath.Join(root, d))
		if err != nil || len(left) != 0 {
			t.Fatalf("%s after the run: %v, %v", d, left, err)
		}
	}
}
