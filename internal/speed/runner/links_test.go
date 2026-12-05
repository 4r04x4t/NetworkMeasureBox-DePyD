package runner

import (
	"os"
	"path/filepath"
	"testing"
)

// GAPS-6 item 7: the bridge or bond of netd's topology is counted at its uplink port.
func TestMonitorOf(t *testing.T) {
	old := TopoFile
	t.Cleanup(func() { TopoFile = old })
	TopoFile = filepath.Join(t.TempDir(), "topology.json")
	if monitorOf("br-pass") != "br-pass" {
		t.Fatal("no file: the link itself")
	}
	write := func(s string) {
		if err := os.WriteFile(TopoFile, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"ip_device":"br-pass","monitor_device":"bond0"}`)
	if monitorOf("br-pass") != "bond0" || monitorOf("eth0") != "eth0" {
		t.Fatal("monitor device not taken")
	}
	write(`{"ip_device":"br-pass","monitor_device":"../x"}`)
	if monitorOf("br-pass") != "br-pass" {
		t.Fatal("a bad name taken")
	}
}
