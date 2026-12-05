//go:build !router

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"nmb/internal/bot/bottest"
)

// S-11g, BOT-WEB: --pair and --check need root (refused before the network); the daemon
// refuses root; without the credential it writes one refusal line and exits 0, having
// opened nothing; --set-secret and --clear-secret need root.
func TestGeneralProfile(t *testing.T) {
	if os.Geteuid() == rootUID {
		return // the refusals below are of a user
	}
	for _, option := range []string{"--pair", "--check"} {
		var out, errOut bytes.Buffer
		code := entry(machine(), []string{option}, &out, &errOut)
		if code != exitFailure || out.Len() != 0 || errOut.String() != "nmb-bot: "+option[2:]+" refused: not_root\n" {
			t.Errorf("%s: exit %d, %q %q", option, code, out.String(), errOut.String())
		}
	}
	if _, err := os.Stat(credentialsDir); err == nil {
		return // a machine with the installed service: --daemon would read its credential
	}
	var out, errOut bytes.Buffer
	if code := entry(machine(), []string{"--daemon"}, &out, &errOut); code != exitOK || !strings.Contains(out.String(), `"bot_refused_no_secret"`) ||
		!strings.Contains(out.String(), `"reason":"missing"`) {
		t.Errorf("--daemon without the credential: exit %d, %q %q", code, out.String(), errOut.String())
	}
	checkSecretVerbsNeedRoot(t)
	if leak := bottest.Leak(out.String() + errOut.String()); leak != "" {
		t.Errorf("output holds %q", leak)
	}
	var help bytes.Buffer
	if code := entry(machine(), []string{"--help"}, &help, &errOut); code != exitOK || !strings.Contains(help.String(), "general build") {
		t.Errorf("--help: exit %d", code)
	}
}

// checkSecretVerbsNeedRoot: --set-secret and --clear-secret are refused for a user, with no
// secret in the output.
func checkSecretVerbsNeedRoot(t *testing.T) {
	t.Helper()
	for _, option := range []string{"--set-secret", "--clear-secret"} {
		var out, errOut bytes.Buffer
		if code := entry(machine(), []string{option}, &out, &errOut); code != exitFailure || errOut.String() != "nmb-bot: refused: not_root\n" {
			t.Errorf("%s as a user: exit %d, %q", option, code, errOut.String())
		}
		if leak := bottest.Leak(out.String() + errOut.String()); leak != "" {
			t.Errorf("output holds %q", leak)
		}
	}
}
