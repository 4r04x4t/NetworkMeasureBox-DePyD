//go:build !router

package maint

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// RESET-R1: the factory reset's request is closed: known parts once each, nothing beside them,
// and no other action carries parts.
func TestResetWantClosed(t *testing.T) {
	bad := []string{
		`{"id":"0123456789abcdef","action":"factory_reset","clear":["login","login"]}`,
		`{"id":"0123456789abcdef","action":"factory_reset","clear":["nmb.conf"]}`,
		`{"id":"0123456789abcdef","action":"factory_reset","clear":["/etc/shadow"]}`,
		`{"id":"0123456789abcdef","action":"factory_reset","unit":"nmb-bot.service"}`,
		`{"id":"0123456789abcdef","action":"factory_reset","file":"bot-settings.conf"}`,
		`{"id":"0123456789abcdef","action":"audit","clear":["login"]}`,
		`{"id":"0123456789abcdef","action":"restart","unit":"nmb-bot.service","clear":[]}`,
		`{"id":"0123456789abcdef","action":"restart","unit":"nmbd.service"}`,
	}
	for _, b := range bad {
		if _, err := ParseWant([]byte(b)); err == nil {
			t.Errorf("taken: %s", b)
		}
	}
	for _, b := range []string{
		`{"id":"0123456789abcdef","action":"factory_reset"}`,
		`{"id":"0123456789abcdef","action":"factory_reset","clear":["vpn","login","bot"],"by":"web"}`,
	} {
		if _, err := ParseWant([]byte(b)); err != nil {
			t.Errorf("refused: %s", b)
		}
	}
}

// RESET-R2: the helper removes only the ticked parts' files, restarts their services, then nmbd;
// a file that cannot be removed fails the reset before nmbd restarts.
func TestFactoryResetApply(t *testing.T) {
	f, _, a := bed()
	st := a.Run([]byte(`{"id":"0123456789abcdef","action":"factory_reset","clear":["login","bot"]}`))
	if st.LastResult != "done" {
		t.Fatalf("result %s %s", st.LastResult, st.Reason)
	}
	if !slices.Equal(f.removed, []string{"/etc/nmb/web-login", "/etc/nmb/bot-secret"}) {
		t.Fatalf("removed %v", f.removed)
	}
	if !slices.Equal(f.resets, []string{"nmb-bot.service", DaemonUnit}) {
		t.Fatalf("restarts %v", f.resets)
	}
	f, _, a = bed()
	f.failRm = "/var/lib/nmb-wg/peers.json"
	st = a.Run([]byte(`{"id":"0123456789abcdef","action":"factory_reset","clear":["vpn"]}`))
	if st.LastResult != "failed" || st.Reason != ReasonRemove || len(f.resets) != 0 {
		t.Fatalf("failed remove: %s %s %v", st.LastResult, st.Reason, f.resets)
	}
	f, _, a = bed()
	a.Run([]byte(`{"id":"0123456789abcdef","action":"factory_reset"}`))
	if len(f.removed) != 0 || !slices.Equal(f.resets, []string{DaemonUnit}) {
		t.Fatalf("no parts: %v %v", f.removed, f.resets)
	}
}

// RESET-R3: the machine refuses a path or unit outside the table and never follows or removes a
// folder.
func TestResetMachineRefuses(t *testing.T) {
	var m Machine
	if m.RemoveFile("/etc/nmb/nmb.conf") != ErrWant || m.RemoveFile(filepath.Join(t.TempDir(), "x")) != ErrWant {
		t.Fatal("a path outside the table was taken")
	}
	if m.ResetRestart("ssh.service") != ErrWant || m.ResetRestart("nmb-netd.service") != ErrWant {
		t.Fatal("a unit outside the table was taken")
	}
	for _, p := range ResetParts() {
		for _, f := range ResetFiles(p) {
			if !filepath.IsAbs(f) || filepath.Clean(f) != f {
				t.Errorf("not a fixed path: %s", f)
			}
		}
	}
	if _, err := os.Lstat("/etc/nmb/web-login"); err != nil && m.RemoveFile("/etc/nmb/web-login") != nil {
		t.Fatal("a missing file is done")
	}
}
