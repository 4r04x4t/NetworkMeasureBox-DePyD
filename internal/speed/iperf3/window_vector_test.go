package iperf3

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/speed/iperf3/client"
)

// The vectors of spec/vectors/speed/iperf3-recv-window.json (FIX-rcvbuf).
func TestRecvWindowVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "vectors", "speed", "iperf3-recv-window.json")) // #nosec G304 -- a vector file of the repository
	if err != nil {
		t.Fatal(err)
	}
	var vf struct {
		Area, Op string
		Vectors  []struct {
			ID    string
			Input struct {
				Budget    int   `json:"budget"`
				Streams   int   `json:"streams"`
				Fixed     bool  `json:"fixed"`
				BufKernel []int `json:"buf_kernel"`
				RTTUs     int64 `json:"rtt_us"`
				MinRTTUs  int64 `json:"min_rtt_us"`
				Ceiling   int   `json:"ceiling"`
				RateBps   int64 `json:"rate_bps"`
			}
			Expect struct {
				Output struct {
					Asked    int     `json:"asked"`
					BoundBps float64 `json:"bound_bps"`
					Limited  string  `json:"limited"`
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "speed" || vf.Op != "iperf3_recv_window" || len(vf.Vectors) < 10 {
		t.Fatalf("vector file: %v (%d vectors)", err, len(vf.Vectors))
	}
	for _, v := range vf.Vectors {
		in, want := v.Input, v.Expect.Output
		w := client.RecvWindow{Known: true, Fixed: in.Fixed, BufBytes: in.BufKernel, RTT: time.Duration(in.RTTUs) * time.Microsecond,
			MinRTT: time.Duration(in.MinRTTUs) * time.Microsecond}
		lim := "absent"
		if l := windowLimited(w, in.Ceiling, float64(in.RateBps)); l != nil {
			lim = map[bool]string{true: "true", false: "false"}[*l]
		}
		asked, bound := sockRecvBuffer(in.Budget, in.Streams), windowBound(w, in.Ceiling)
		if asked != want.Asked || math.Abs(bound-want.BoundBps) > 1e-6*want.BoundBps || lim != want.Limited {
			t.Errorf("%s: asked %d bound %v limited %s, want %+v", v.ID, asked, bound, lim, want)
		}
	}
}
