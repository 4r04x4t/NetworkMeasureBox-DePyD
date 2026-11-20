//go:build !nmbprobe

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Second check of RT-1043b1, finding 1: without the build tag nmbprobe there is no way into
// the daemon body without the proof of the filter, for this helper either. Built that way it
// says so, exits with its own code and leaves the run folder as it found it. (The body itself
// is tested in the build with the tag: body_probe_test.go, run by router:seccomp-trace.)
func TestNoBodyWithoutTheTag(t *testing.T) {
	root := runRoot(t)
	var out, errOut bytes.Buffer
	code := runProbe(&out, &errOut, root)
	if code != exitNoBody || out.Len() != 0 || !strings.Contains(errOut.String(), "built without the tag nmbprobe") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	left, err := os.ReadDir(filepath.Join(root, folderName))
	if err != nil || len(left) != 0 {
		t.Fatalf("the run folder after the run: %v, %v", left, err)
	}
}
