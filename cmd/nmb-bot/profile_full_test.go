//go:build !router

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"nmb/internal/bot/bottest"
)

// S-11g: in the general build --pair and --check are the router's and are usage errors; the
// daemon refuses root; without the credential it writes one refusal line and exits 0, having
// opened nothing; --set-secret and --clear-secret need root.
func TestGeneralProfile(t *testing.T) {
	for _, option := range []string{"--pair", "--check"} {
		var out, errOut bytes.Buffer
		code := entry(machine(), []string{option}, &out, &errOut)
		if code != exitUsage || out.Len() != 0 || errOut.String() != "nmb-bot: "+option+" is not available in this build\n" {
			t.Errorf("%s: exit %d, %q %q", option, code, out.String(), errOut.String())
		}
	}
	if os.Geteuid() == rootUID {
		return // the refusals below are of a user
	}
	if _, err := os.Stat(credentialsDir); err == nil {
		return // a machine with the installed service: --daemon would read its credential
	}
	var out, errOut bytes.Buffer
	if code := entry(machine(), []string{"--daemon"}, &out, &errOut); code != exitOK || !strings.Contains(out.String(), `"bot_refused_no_secret"`) ||
		!strings.Contains(out.String(), `"reason":"missing"`) {
		t.Errorf("--daemon without the credential: exit %d, %q %q", code, out.String(), errOut.String())
	}
	for _, option := range []string{"--set-secret", "--clear-secret"} {
		var out, errOut bytes.Buffer
		if code := entry(machine(), []string{option}, &out, &errOut); code != exitFailure || errOut.String() != "nmb-bot: refused: not_root\n" {
			t.Errorf("%s as a user: exit %d, %q", option, code, errOut.String())
		}
	}
	if leak := bottest.Leak(out.String() + errOut.String()); leak != "" {
		t.Errorf("output holds %q", leak)
	}
	var help bytes.Buffer
	if code := entry(machine(), []string{"--help"}, &help, &errOut); code != exitOK || !strings.Contains(help.String(), "general build") {
		t.Errorf("--help: exit %d", code)
	}
}
