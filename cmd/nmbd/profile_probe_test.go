//go:build router

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Router addendum of M-01 (REQ-RE-0069, NF-M01-8 in part): the router's probe pings the default
// of [probe] targets of spec/config/keys.json, every 500 ms, never a loopback target, with the
// stick's folder and files of uid 372 and mode 0700 (the vfat mount's umask), each file below the
// init script's fsize limit, and its randomness from kernrand (no crypto/rand, memory.sh).
func TestRouterProbeDefaults(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "config", "keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	var keys struct {
		Keys map[string]struct {
			Default string `json:"default"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	k, ok := keys.Keys["probe.targets"]
	if !ok || k.Default != routerProbeTargets {
		t.Fatalf("keys.json default %q, router %q", k.Default, routerProbeTargets)
	}
}

// The probe's configuration of the router profile (see TestRouterProbeDefaults).
func TestRouterProbeConfig(t *testing.T) {
	p := routerProbe()
	if p == nil || len(p.Targets) != strings.Count(routerProbeTargets, ",")+1 || p.Interval != 500*time.Millisecond || p.AllowLoopback {
		t.Fatalf("probe %+v", p)
	}
	d := p.Data
	if d.Path != "/mnt/nmb-data/nmb" || d.Rule.UID != routerUID || d.Rule.Mode != 0o700 || !d.Rule.Persistent ||
		d.File.UID != routerUID || d.File.Mode != 0o700 || d.File.MaxBytes >= 16384 || p.Random == nil || p.Open == nil {
		t.Fatalf("data place %+v", d)
	}
}
