//go:build !router

package main

import (
	"bytes"
	"strings"
	"testing"
)

// Brief D1: in every build but the router's the bot's options are usage errors that say so,
// and nothing is read or opened.
func TestNotAvailableInThisBuild(t *testing.T) {
	for _, option := range []string{"--daemon", "--set-secret", "--clear-secret", "--pair", "--check"} {
		var out, errOut bytes.Buffer
		code := entry(machine(), []string{option}, &out, &errOut)
		if code != exitUsage || out.Len() != 0 || errOut.String() != "nmb-bot: "+option+" is not available in this build\n" {
			t.Errorf("%s: exit %d, %q %q", option, code, out.String(), errOut.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := entry(machine(), []string{"--help"}, &out, &errOut); code != exitOK || !strings.HasPrefix(out.String(), "Usage: nmb-bot ") {
		t.Errorf("--help: exit %d", code)
	}
}
