//go:build !router

package main

import (
	"bytes"
	"strings"
	"testing"

	"nmb/internal/donate"
)

// SUPPORT: --donate prints every address of internal/donate and exits 0, alone; beside another
// option it is a usage error; other commands are not taken.
func TestDonate(t *testing.T) {
	var out, errOut bytes.Buffer
	code, ok := donateEntry([]string{"--donate"}, &out, &errOut)
	if !ok || code != 0 || errOut.Len() != 0 || !strings.Contains(usage, "\n  --donate ") {
		t.Fatalf("exit %d %v, stderr %q", code, ok, errOut.String())
	}
	for _, a := range donate.Addresses() {
		if !strings.Contains(out.String(), "  "+a.Network+": "+a.Address+"\n") {
			t.Errorf("no %s in %q", a.Key, out.String())
		}
	}
	if code, ok := donateEntry([]string{"--donate", "--status"}, &out, &errOut); !ok || code != exitUsage {
		t.Errorf("with --status: %d %v", code, ok)
	}
	if _, ok := donateEntry([]string{"--status"}, &out, &errOut); ok {
		t.Error("--status taken")
	}
}
