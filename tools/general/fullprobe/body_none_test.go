//go:build !nmbprobe && !router

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/sandbox"
)

// Brief P-10a B1: without the build tag nmbprobe there is no way into the daemon body without
// the proof of the filter, for this helper either. Built that way it says so, exits with its
// own code and leaves the folders as it found them.
func TestNoBodyWithoutTheTag(t *testing.T) {
	root := probeRoot(t)
	var out, errOut bytes.Buffer
	clk := clock.New(nil, nil)
	code := run([]string{"--root", root, "--seconds", "5"}, &out, &errOut, sandbox.Unsupported, clk, clk.Mono())
	if code != exitNoBody || out.Len() != 0 || !strings.Contains(errOut.String(), "built without the tag nmbprobe") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	for _, d := range []string{"run/nmbd", "lib/nmbd", "etc"} {
		left, err := os.ReadDir(filepath.Join(root, d))
		if err != nil || len(left) != 0 {
			t.Fatalf("%s after the run: %v, %v", d, left, err)
		}
	}
}

// The system modes too: built without the tag nothing of nmbd's code runs, not even the
// places of fulld.System (no read of /etc/passwd).
func TestNoSystemModeWithoutTheTag(t *testing.T) {
	for _, m := range systemModes() {
		var out, errOut bytes.Buffer
		clk := clock.New(nil, nil)
		code := run([]string{"--" + m}, &out, &errOut, sandbox.Unsupported, clk, clk.Mono())
		if code != exitNoBody || out.Len() != 0 || !strings.Contains(errOut.String(), "built without the tag nmbprobe") {
			t.Errorf("--%s: exit %d, stdout %q, stderr %q", m, code, out.String(), errOut.String())
		}
	}
}
