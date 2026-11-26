package main

import (
	"context"
	"strings"
	"testing"
	"time"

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

// steppedWall is a clock whose wall time was stepped: Wall() is off by step against the time the
// runtime reads when a socket deadline is set, as when the machine's clock is set between the
// two readings (NTP after a boot without a battery clock; a time-sync step on the gate PC).
type steppedWall struct {
	clock.Clock
	step time.Duration
}

func (c steppedWall) Wall() time.Time { return c.Clock.Wall().Add(c.step) }

// FIX-netxdl: the workload's socket deadlines do not depend on the wall clock. With a deadline
// made from Wall(), a wall clock set forward by more than the bound after that reading (here:
// a Wall() an hour behind) put the deadline in the past and every read ended "i/o timeout" with
// nearly the whole bound left.
func TestNetWorkloadWallClockStep(t *testing.T) {
	for _, step := range []time.Duration{-time.Hour, -2 * netBound, time.Hour} {
		if err := netWorkload(context.Background(), steppedWall{clock.New(nil, nil), step}); err != nil {
			t.Errorf("wall clock off by %v: %v", step, err)
		}
	}
}
