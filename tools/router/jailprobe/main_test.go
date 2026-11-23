package main

import (
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/sandbox"
)

// The probe installs with On unless --no-sandbox, reports the state and returns after --once.
func TestProbeModes(t *testing.T) {
	for _, c := range []struct {
		args []string
		want sandbox.Mode
	}{{[]string{"--once"}, sandbox.On}, {[]string{"--no-sandbox", "--once"}, sandbox.Off}} {
		var got sandbox.Mode = -1
		var out strings.Builder
		rc := run(c.args, &out, &out, func(m sandbox.Mode) sandbox.State { got = m; return sandbox.Unsupported }, clock.New(nil, nil))
		if rc != exitOK || got != c.want || !strings.Contains(out.String(), "sandbox unsupported") {
			t.Errorf("%v: rc %d mode %d out %q", c.args, rc, got, out.String())
		}
	}
	if rc := run([]string{"x"}, &strings.Builder{}, &strings.Builder{}, nil, nil); rc != exitUsage {
		t.Errorf("extra argument: rc %d", rc)
	}
}

// SPD1-R4: --net makes the speed engines' sockets on loopback and says so; it fails the run
// when they cannot be made.
func TestProbeNet(t *testing.T) {
	var out strings.Builder
	rc := run([]string{"--no-sandbox", "--once", "--net"}, &out, &out, func(sandbox.Mode) sandbox.State { return sandbox.Unsupported }, clock.New(nil, nil))
	if rc != exitOK || !strings.Contains(out.String(), "jailprobe: net ok") {
		t.Fatalf("rc %d out %q", rc, out.String())
	}
}
