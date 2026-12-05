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

// LOGFIX 6: the status names the gate's state and its last skip.
func TestAutoDetailsGateState(t *testing.T) {
	st := runner.Status{Gate: runner.GateStatus{Known: true, State: runner.GateStateBusy, LastGatedTS: 42, Gated: true}}
	got := map[string]any{}
	for _, m := range autoDetails(st) {
		got[m.Name] = m.Value
	}
	if got["speed_gate"] != runner.GateStateBusy || got["speed_gate_last_skip_ts"] != int64(42) {
		t.Fatalf("%v", got)
	}
}
