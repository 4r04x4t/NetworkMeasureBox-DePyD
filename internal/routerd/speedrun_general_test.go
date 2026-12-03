//go:build !router

package routerd

import (
	"testing"

	"nmb/internal/speed/runner"
)

// M04C-R9: the engine set's members, each name within the 32 bytes of a details member.
func TestStatusEnginesMembers(t *testing.T) {
	var st runner.Status
	if m := engineDetails(st); m != nil {
		t.Fatalf("no set: %v", m)
	}
	st.Engines, st.LastEngine = []string{"librespeed", "iperf3"}, "iperf3"
	m := engineDetails(st)
	if len(m) != 2 || m[0].Name != "speed_engines" || m[0].Value != "librespeed,iperf3" || m[1].Value != "iperf3" {
		t.Fatalf("members %v", m)
	}
	for _, x := range m {
		if len(x.Name) > 32 {
			t.Errorf("%s too long", x.Name)
		}
	}
}
