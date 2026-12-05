//go:build !router && linux

package capture

import (
	"encoding/json"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/testbed/tier"
)

// TestHarnessUnit runs under nmb-capture.service's sandbox (tools/unit-harness.sh): the one
// capability is CAP_NET_RAW, an AF_PACKET capture on one of the box's links works for a second
// and writes its status and .pcap, and an internet socket is refused (RestrictAddressFamilies).
func TestHarnessUnit(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_UNIT_HARNESS") // tools/unit-harness.sh
	st, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(st), "\n") {
		if strings.HasPrefix(l, "CapEff:") && strings.TrimSpace(strings.TrimPrefix(l, "CapEff:")) != "0000000000002000" {
			t.Fatalf("capabilities: %s (want CAP_NET_RAW only)", l)
		}
	}
	if fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0); err == nil {
		_ = syscall.Close(fd)
		t.Fatal("an AF_INET socket must be refused")
	}
	links := OwnLinks()
	if len(links) == 0 {
		t.Fatal("no link of the box is readable under the sandbox")
	}
	f := Folder{Path: t.TempDir()}
	b, _ := json.Marshal(Want{ID: id1, Action: ActStart, Iface: links[0], Secs: 1})
	if err := f.WriteAtomic(WantName, b); err != nil {
		t.Fatal(err)
	}
	h := Helper{F: f, Links: OwnLinks, Open: OpenPacket, Now: time.Now}
	got, ran := h.Once()
	if !ran || got.State != StDone || got.End != EndTime {
		t.Fatalf("%+v", got)
	}
	if _, ok := f.ModTime(PcapName); !ok {
		t.Fatal("no .pcap")
	}
	t.Logf("captured on %s: %d packets", links[0], got.Packets)
}
