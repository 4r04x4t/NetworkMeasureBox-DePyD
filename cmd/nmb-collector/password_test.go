//go:build !router

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"nmb/internal/collector/auth"
	"nmb/internal/collector/settings"
)

func runIn(t *testing.T, dir, stdin string, args ...string) (int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(append([]string{"--data", dir}, args...), env{stdout: &out, stderr: &errb, stdin: strings.NewReader(stdin), clk: testClock()})
	return code, errb.String()
}

func TestSetPasswordFromPipeWritesPythonForm(t *testing.T) {
	dir := t.TempDir()
	if code, msg := runIn(t, dir, "collector-pass-1\n", "set-password"); code != exitOK {
		t.Fatalf("set-password: %d %s", code, msg)
	}
	s, err := settings.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.AdminPassword, "pbkdf2$") || !auth.Verify(s.AdminPassword, []byte("collector-pass-1")) {
		t.Fatalf("stored %q does not verify", s.AdminPassword)
	}
	data, _ := os.ReadFile(dir + "/collector.json") // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
	if strings.Contains(string(data), "collector-pass-1") {
		t.Fatal("the password itself is in collector.json")
	}
}

func TestSetPasswordRefusals(t *testing.T) {
	dir := t.TempDir()
	for _, in := range []string{"short\n", strings.Repeat("x", 200) + "\n", "with\x01control\n", ""} {
		if code, _ := runIn(t, dir, in, "set-password"); code != exitRefused {
			t.Errorf("%q: %d, want refused", in, code)
		}
	}
	if code, _ := runIn(t, dir, "", "set-password", "collector-pass-1"); code != exitUsage {
		t.Errorf("password as an argument: %d, want usage", code)
	}
	if s, _ := settings.Load(dir); s.AdminPassword != "" {
		t.Fatal("a refused password was stored")
	}
}

func TestDefaultPortIs8600(t *testing.T) {
	unit, err := os.ReadFile("../../packaging/systemd/nmb-collector.service")
	if err != nil {
		t.Fatal(err)
	}
	if DefaultPort != 8600 || !strings.Contains(string(unit), "serve --port 8600\n") {
		t.Fatalf("port %d; the unit must start serve on 8600", DefaultPort)
	}
}
