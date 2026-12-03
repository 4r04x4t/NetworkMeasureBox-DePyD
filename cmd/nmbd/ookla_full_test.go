//go:build !router

package main

import (
	"bytes"
	"strings"
	"testing"

	"nmb/internal/sandbox"
)

// M-10: --ookla-* stand alone; other options are run's; a lone one goes through Require first.
func TestOoklaCommandArgs(t *testing.T) {
	var out, errb bytes.Buffer
	if _, done := ooklaCommand(sandbox.Outcome{}, []string{"--status"}, &out, &errb); done {
		t.Fatal("--status taken")
	}
	if code, done := ooklaCommand(sandbox.Outcome{}, []string{"--ookla-install", "--daemon"}, &out, &errb); !done || code != exitUsage ||
		!strings.Contains(errb.String(), "takes no other option") {
		t.Fatalf("misuse %d %v %q", code, done, errb.String())
	}
	errb.Reset()
	if code, done := ooklaCommand(sandbox.Outcome{}, []string{"--ookla-accept"}, &out, &errb); !done || code == 0 {
		t.Fatalf("no proof of the filter: %d %v", code, done)
	}
}
