//go:build !router

package svc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The unit holds what brief N-13 8 asks: its own user, CAP_NET_ADMIN only, netlink and unix sockets only,
// the sandbox lines, its own folders, memory and task bounds.
func TestUnit(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "packaging", "systemd", "nmb-wg.service")) // #nosec G304 -- a packaging file of this repository
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "[") {
			keys = append(keys, l)
		}
	}
	for _, want := range []string{"ExecStart=/usr/bin/nmb-wg --serve", "User=nmb-wg", "NoNewPrivileges=yes",
		"CapabilityBoundingSet=CAP_NET_ADMIN", "AmbientCapabilities=CAP_NET_ADMIN", "ProtectSystem=strict",
		"RestrictAddressFamilies=AF_UNIX AF_NETLINK", "SystemCallFilter=@system-service", "MemoryDenyWriteExecute=yes",
		"RuntimeDirectory=" + filepath.Base(filepath.Dir(SocketPath)), "StateDirectory=" + filepath.Base(StateDir), "MemoryMax=32M", "TasksMax=16"} {
		if !slices.Contains(keys, want) {
			t.Errorf("unit lacks %q", want)
		}
	}
	for _, k := range keys {
		if strings.Contains(k, "AF_INET") || strings.Contains(k, "CAP_NET_RAW") || strings.Contains(k, "CAP_SYS_") || strings.Contains(k, "CAP_NET_BIND") || k == "User=root" {
			t.Errorf("unit grants %q", k)
		}
	}
}
