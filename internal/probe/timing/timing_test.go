package timing

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// T-M01-28 (KF-0052, KF-0253), T-M01-01 (REQ-RM-0005, REQ-PP-0028, selection part): the
// vectors of spec/vectors/probe/rtt-select.json.
func TestRTTSelectVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "vectors", "probe", "rtt-select.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vf struct {
		Area, Op string
		Vectors  []struct {
			ID    string
			Input struct {
				RTTMonoNs  int64  `json:"rtt_mono_ns"`
				WallTxNs   int64  `json:"wall_tx_ns"`
				WallRxNs   int64  `json:"wall_rx_ns"`
				KernelRxNs *int64 `json:"kernel_rx_ns"`
			}
			Expect struct {
				Output struct {
					RTTNs  int64 `json:"rtt_ns"`
					Source string
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "probe" || vf.Op != "rtt_select" || len(vf.Vectors) < 8 {
		t.Fatalf("vector file: %v", err)
	}
	names := map[Source]string{Mono: "mono", Kernel: "kernel"}
	for _, v := range vf.Vectors {
		in := v.Input
		r := Readings{RTTMono: time.Duration(in.RTTMonoNs), WallTx: in.WallTxNs, WallRx: in.WallRxNs}
		if in.KernelRxNs != nil {
			r.KernelRx, r.KernelOK = *in.KernelRxNs, true
		}
		rtt, src := Select(r)
		if int64(rtt) != v.Expect.Output.RTTNs || names[src] != v.Expect.Output.Source {
			t.Errorf("%s: %v from %s, want %d ns from %s", v.ID, rtt, names[src], v.Expect.Output.RTTNs, v.Expect.Output.Source)
		}
	}
}

// Stored microseconds: floor, at least 1, capped below 2^32.
func TestMicros(t *testing.T) {
	for d, want := range map[time.Duration]uint32{0: 1, 999: 1, 1000: 1, 1999: 1, 2000: 2, 20*time.Millisecond + 999: 20000,
		-5: 1, time.Duration(1<<32) * time.Microsecond: 1<<32 - 1} {
		if got := Micros(d); got != want {
			t.Errorf("Micros(%d) = %d, want %d", d, got, want)
		}
	}
}
