//go:build !router

package svc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The unit holds what brief N-12 8 asks: its own user, CAP_NET_BIND_SERVICE only, no netlink,
// the sandbox lines, its own folders, memory and task bounds.
func TestUnit(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "packaging", "systemd", "nmb-adblock.service")) // #nosec G304 -- a packaging file of this repository
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "[") {
			keys = append(keys, l)
		}
	}
	for _, want := range []string{"ExecStart=/usr/bin/nmb-adblock --serve", "User=nmb-adblock", "NoNewPrivileges=yes",
		"CapabilityBoundingSet=CAP_NET_BIND_SERVICE", "AmbientCapabilities=CAP_NET_BIND_SERVICE", "ProtectSystem=strict",
		"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6", "SystemCallFilter=@system-service", "MemoryDenyWriteExecute=yes",
		"RuntimeDirectory=" + filepath.Base(filepath.Dir(SocketPath)), "StateDirectory=" + filepath.Base(StateDir), "MemoryMax=64M"} {
		if !slices.Contains(keys, want) {
			t.Errorf("unit lacks %q", want)
		}
	}
	for _, k := range keys {
		if strings.Contains(k, "AF_NETLINK") || strings.Contains(k, "CAP_NET_RAW") || strings.Contains(k, "CAP_NET_ADMIN") || k == "User=root" {
			t.Errorf("unit grants %q", k)
		}
	}
}
