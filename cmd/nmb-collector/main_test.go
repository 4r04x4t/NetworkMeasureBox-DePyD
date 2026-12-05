//go:build !router

package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func runCmd(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(append([]string{"--data", dir}, args...), env{stdout: &out, stderr: &errb})
	return code, out.String(), errb.String()
}

func TestTokenLifecycle(t *testing.T) {
	dir := t.TempDir()
	code, key, _ := runCmd(t, dir, "token-add", "shop-1")
	if code != exitOK || !strings.HasPrefix(key, "nmbc_") || len(strings.TrimSpace(key)) != 37 {
		t.Fatalf("token-add: %d %q", code, key)
	}
	if code, _, _ := runCmd(t, dir, "token-add", "shop-1"); code != exitRefused {
		t.Errorf("same name twice: %d, want refused", code)
	}
	if code, _, _ := runCmd(t, dir, "token-add", "bad name"); code != exitRefused {
		t.Errorf("bad name: %d, want refused", code)
	}
	data, _ := os.ReadFile(dir + "/collector.json") // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
	if strings.Contains(string(data), strings.TrimSpace(key)) {
		t.Fatal("the key itself is in collector.json")
	}
	if code, _, _ := runCmd(t, dir, "token-revoke", "shop-1"); code != exitOK {
		t.Fatalf("token-revoke: %d", code)
	}
	if _, list, _ := runCmd(t, dir, "token-list"); !strings.Contains(list, `"shop-1"	revoked`) {
		t.Errorf("token-list after revoke: %q", list)
	}
	if code, _, _ := runCmd(t, dir, "token-revoke", "shop-1"); code != exitRefused {
		t.Errorf("revoke twice: %d", code)
	}
}

func TestServeRefusesPlainOffLoopback(t *testing.T) {
	dir := t.TempDir()
	code, _, msg := runCmd(t, dir, "serve", "--plain", "--host", "0.0.0.0", "--port", "1")
	if code != exitRefused || !strings.Contains(msg, "loopback") {
		t.Fatalf("plain on 0.0.0.0: %d %q", code, msg)
	}
	if code, _, _ := runCmd(t, dir, "serve", "--cert", "x"); code != exitUsage {
		t.Errorf("--cert without --key: %d, want usage", code)
	}
}

func TestServeRefusesLinkedFolder(t *testing.T) {
	base := t.TempDir()
	if err := os.Symlink(t.TempDir(), base+"/link"); err != nil {
		t.Skip(err)
	}
	if code, _, _ := runCmd(t, base+"/link", "serve", "--plain"); code != exitRefused {
		t.Errorf("serve on a linked folder: %d, want refused", code)
	}
}

func TestUsage(t *testing.T) {
	for _, a := range [][]string{{}, {"nope"}, {"token-add"}, {"token-add", "a", "b"}, {"tls-set", "x"}} {
		if code, _, _ := runCmd(t, t.TempDir(), a...); code != exitUsage {
			t.Errorf("%v: %d, want usage", a, code)
		}
	}
}

// TestNmbdHasNoCollectorServer: nmbd and the router build link none of the server's packages
// (brief S-13 9.1), and the collector links none of the box's network, store or web code.
func TestNmbdHasNoCollectorServer(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go tool")
	}
	for _, c := range []struct{ tags, pkg string }{{"", "nmb/cmd/nmbd"}, {"router", "nmb/cmd/nmbd"}, {"router", "nmb/cmd/nmb-bot"}} {
		deps := goDeps(t, c.tags, c.pkg)
		for _, bad := range []string{"nmb/internal/collector/server", "nmb/internal/collector/store", "nmb/internal/collector/settings"} {
			if strings.Contains(deps, bad+"\n") {
				t.Errorf("%s (tags %q) links %s", c.pkg, c.tags, bad)
			}
		}
	}
	deps := goDeps(t, "", "nmb/cmd/nmb-collector")
	for _, bad := range []string{"nmb/internal/netx", "nmb/internal/store/sqlite", "nmb/internal/web", "nmb/internal/speed/", "nmb/internal/probe"} {
		if strings.Contains(deps, bad) {
			t.Errorf("nmb-collector links %s", bad)
		}
	}
}

func goDeps(t *testing.T, tags, pkg string) string {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", "-tags", tags, pkg) // #nosec G204 -- the test's own fixed command
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("go list: %v", err)
	}
	return string(out)
}
