//go:build !router

package ooklasvc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The unit of nmb-ookla.service has every hardening key the decision of 2026-12-03 asks for,
// runs as its own user, and names the socket and folders the code uses.
func TestUnitHardening(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "packaging", "systemd", "nmb-ookla.service")) // #nosec G304 -- a packaging file of this repository
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "[") {
			keys = append(keys, l)
		}
	}
	for _, want := range []string{
		"ExecStart=/usr/bin/nmb-ookla --serve", "User=nmb-ookla", "NoNewPrivileges=yes", "CapabilityBoundingSet=",
		"AmbientCapabilities=", "ProtectSystem=strict", "PrivateTmp=yes", "ProtectHome=yes", "PrivateDevices=yes",
		"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK", "RestrictSUIDSGID=yes", "SystemCallArchitectures=native",
		"SystemCallFilter=@system-service", "RuntimeDirectory=" + filepath.Base(filepath.Dir(SocketPath)),
		"StateDirectory=" + filepath.Base(Base) + "/home",
	} {
		if !slices.Contains(keys, want) {
			t.Errorf("unit lacks %q", want)
		}
	}
	for _, k := range keys {
		if strings.HasPrefix(k, "User=root") || strings.HasPrefix(k, "AmbientCapabilities=C") || strings.HasPrefix(k, "CapabilityBoundingSet=C") {
			t.Errorf("unit grants %q", k)
		}
	}
	if HomeDir(Base) != filepath.Join(filepath.Dir(Base), filepath.Base(Base), "home") {
		t.Error("home is not the StateDirectory")
	}
}
