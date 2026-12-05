//go:build !router

package main

import (
	"bytes"
	"go/build"
	"nmb/internal/clock"
	fakeclock "nmb/internal/testbed/clock"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func runCmd(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(append([]string{"--data", dir}, args...), env{stdout: &out, stderr: &errb, clk: testClock()})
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
		t.Fatal(err)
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
	for _, c := range []struct{ tags, pkg string }{{"", "nmb/cmd/nmbd"}, {"router", "nmb/cmd/nmbd"}, {"router", "nmb/cmd/nmb-bot"}} {
		deps := goDeps(t, c.tags, c.pkg)
		for _, bad := range []string{"nmb/internal/collector/server", "nmb/internal/collector/store", "nmb/internal/collector/settings", "nmb/internal/collector/logstore"} {
			if strings.Contains(deps, bad+"\n") {
				t.Errorf("%s (tags %q) links %s", c.pkg, c.tags, bad)
			}
		}
	}
	deps := goDeps(t, "", "nmb/cmd/nmb-collector")
	if !strings.Contains(deps, "nmb/internal/collector/server\n") {
		t.Fatal("the dependency walk missed the collector's own server")
	}
	for _, bad := range []string{"nmb/internal/netx", "nmb/internal/store/sqlite", "nmb/internal/web", "nmb/internal/speed/", "nmb/internal/probe"} {
		if strings.Contains(deps, bad) {
			t.Errorf("nmb-collector links %s", bad)
		}
	}
}

// goDeps lists the module's packages pkg links on linux with cgo off and the given tags, one per
// line, read from the source with go/build (no go tool, no network, no module cache).
func goDeps(t *testing.T, tags, pkg string) string {
	t.Helper()
	root := moduleRoot(t)
	ctx := build.Default
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = "linux", "amd64", false
	if tags != "" {
		ctx.BuildTags = strings.Split(tags, ",")
	}
	seen := map[string]bool{}
	var walk func(string)
	walk = func(p string) {
		if seen[p] {
			return
		}
		seen[p] = true
		rel, ok := strings.CutPrefix(p, "nmb/")
		if !ok {
			return
		}
		bp, err := ctx.ImportDir(filepath.Join(root, filepath.FromSlash(rel)), 0)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		for _, im := range bp.Imports {
			walk(im)
		}
	}
	walk(pkg)
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return strings.Join(out, "\n") + "\n"
}

// moduleRoot is the folder of go.mod above the test's working folder.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			t.Fatal("no go.mod above the test")
		}
		dir = up
	}
}

// testClock is the commands' fake clock at a fixed day (2026-01-01 UTC).
func testClock() clock.Clock {
	return fakeclock.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC)
}
