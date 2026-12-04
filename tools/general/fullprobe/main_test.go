//go:build !router

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/fulld"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
	"nmb/internal/testbed/host"
)

// TestMain gives the test binary its own HOME, TMPDIR and GOTMPDIR and fails it when a test
// leaves anything there (brief F-06 5.2.2 point 1, KF-0290).
func TestMain(m *testing.M) { host.Main(m) }

// probeRoot is a root of the test bed with the three folders the helper wants.
func probeRoot(t *testing.T) string {
	t.Helper()
	root, err := host.Layout(t).Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []struct {
		path string
		mode os.FileMode
	}{{"run", 0o755}, {"run/nmbd", 0o750}, {"lib", 0o755}, {"lib/nmbd", 0o700}, {"etc", 0o755}} {
		if err := os.Mkdir(filepath.Join(root, d.path), d.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(root, d.path), d.mode); err != nil { // #nosec G302 -- the modes the daemon's folders have
			t.Fatal(err)
		}
	}
	return root
}

// The arguments: an absolute, clean root and a run time inside the bounds; anything else is
// the usage line with the marker and exit code 2, and nothing is run.
func TestUsage(t *testing.T) {
	root := probeRoot(t)
	for _, args := range [][]string{nil, {"--root", root}, {"--seconds", "10"}, {"--root", "relative", "--seconds", "10"},
		{"--root", root + "/", "--seconds", "10"}, {"--root", root, "--seconds", "4"}, {"--root", root, "--seconds", "3601"},
		{"--root", root, "--seconds", "10", "extra"}, {"--root", root, "--seconds", "10", "--no-sandbox"}} {
		var out, errOut bytes.Buffer
		clk := clock.New(nil, nil)
		if code := run(args, &out, &errOut, sandbox.Unsupported, clk, clk.Mono()); code != exitUsage || out.Len() != 0 || !strings.Contains(errOut.String(), marker) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out.String(), errOut.String())
		}
	}
	if _, ok := parse([]string{"--root", root, "--seconds", "5", "--speedtest"}, &bytes.Buffer{}); !ok {
		t.Error("a valid command line was refused")
	}
}

// The places below the root are the full profile's, all the caller's own, and the run folder is
// the daemon's folder below DIR/run with mode 0750.
func TestPlacesBelowTheRoot(t *testing.T) {
	root := probeRoot(t)
	p := places(root)
	uid := uint32(os.Getuid()) // #nosec G115 -- never negative on Linux
	want := fulld.Places{RunRoot: filepath.Join(root, "run"), StateRoot: filepath.Join(root, "lib"), ConfFolder: filepath.Join(root, "etc"),
		WebLogin: filepath.Join(root, "etc", "web-login"), RootUID: uid, UID: uid, GID: uint32(os.Getgid()), Known: true, Links: true} // #nosec G115 -- never negative on Linux
	if p != want {
		t.Fatalf("places %+v, want %+v", p, want)
	}
	if f := p.Folder(); f.Root != want.RunRoot || f.Name != "nmbd" || f.Rule.Mode != 0o750 {
		t.Fatalf("folder %+v", f)
	}
}

// The helper's lines name it as a test helper in every build, and the exit codes of its own
// are apart from the daemon's.
func TestMarkerAndCodes(t *testing.T) {
	if !strings.HasPrefix(marker, "fullprobe: test helper of P-10a, never packaged") {
		t.Fatal(marker)
	}
	for _, c := range []int{exitUsage, exitNoBody, exitClient} {
		if c == routerd.ExitOK || c == routerd.ExitFailure || c == routerd.ExitPanic {
			t.Fatalf("exit code %d is one of the daemon's", c)
		}
	}
}
