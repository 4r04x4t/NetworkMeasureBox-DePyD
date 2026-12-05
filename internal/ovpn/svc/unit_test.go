//go:build !router

package svc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The unit holds brief N-14 4.1: its own user, CAP_NET_ADMIN only, the tun device only, the
// sandbox lines, its own folders, and no way into nmbd's configuration or state.
func TestUnitForbidden(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "packaging", "systemd", "nmb-ovpn.service")) // #nosec G304 -- a packaging file of this repository
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "[") {
			keys = append(keys, l)
		}
	}
	for _, want := range []string{"ExecStart=/usr/bin/nmb-ovpn --serve", "User=" + serviceUser, "NoNewPrivileges=yes",
		"CapabilityBoundingSet=CAP_NET_ADMIN", "AmbientCapabilities=CAP_NET_ADMIN", "ProtectSystem=strict",
		"DevicePolicy=closed", "DeviceAllow=/dev/net/tun rw", "SystemCallFilter=@system-service",
		"MemoryDenyWriteExecute=yes", "RuntimeDirectory=" + filepath.Base(runDir), "StateDirectory=" + filepath.Base(StateDir),
		"StateDirectoryMode=0700", "UMask=0077", "InaccessiblePaths=-/etc/nmb -/var/lib/nmb -/var/lib/nmb-wg -/var/lib/nmb-netd"} {
		if !slices.Contains(keys, want) {
			t.Errorf("unit lacks %q", want)
		}
	}
	for _, k := range keys {
		if strings.Contains(k, "CAP_NET_RAW") || strings.Contains(k, "CAP_SYS_") || strings.Contains(k, "CAP_SETUID") || k == "User=root" {
			t.Errorf("unit grants %q", k)
		}
	}
	if filepath.Dir(SocketPath) != runDir || filepath.Dir(MgmtSocket) != runDir {
		t.Fatal("sockets outside the runtime folder")
	}
}
