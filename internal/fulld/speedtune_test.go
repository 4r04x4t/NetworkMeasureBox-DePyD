//go:build !router

package fulld

import (
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/speed/iperf3"
)

// SPEED-TUNE: the general build's iPerf3 engine and its web page take the PC/Pi limits, which
// cover the whole range nmb.conf allows for iperf.parallel and iperf.duration; the router's
// limits (4 streams, 15 s) would refuse a valid plan of 8 streams or 30 s.
func TestGeneralIperfLimitsCoverTheSchema(t *testing.T) {
	if GeneralLimits() != iperf3.DefaultLimits() {
		t.Fatalf("general limits %+v, want the brief's %+v", GeneralLimits(), iperf3.DefaultLimits())
	}
	tab := schema.Load()
	par, ok1 := tab.Lookup("iperf.parallel")
	dur, ok2 := tab.Lookup("iperf.duration")
	if !ok1 || !ok2 || !par.Max.Set || !dur.Max.Set {
		t.Fatal("iperf.parallel or iperf.duration has no maximum in the schema")
	}
	lim := GeneralLimits()
	if float64(lim.MaxStreams) != par.Max.Value || float64(lim.MaxDuration/time.Second) != dur.Max.Value {
		t.Fatalf("limits %d streams %v, schema max %v streams %v s", lim.MaxStreams, lim.MaxDuration,
			par.Max.Value, dur.Max.Value)
	}
	if _, err := iperf3.New(iperf3.Deps{Random: func([]byte) error { return nil }, Version: "t"}, lim); err != nil {
		t.Fatalf("engine refuses the general limits: %v", err)
	}
	web := Places{}.webSettings().ws.Limits
	if float64(web.MaxStreams) != par.Max.Value || float64(web.MaxDuration) != dur.Max.Value {
		t.Fatalf("web page limits %+v, want the general engine's", web)
	}
}

// SPEED-TUNE, REQ-CL-0075 (Q-27): Fast.com over TLS only where the CPU has AES instructions.
func TestFastComTLSOnlyWithAES(t *testing.T) {
	if fastComConfig(true).PlainHTTP {
		t.Fatal("a CPU with AES instructions measures over plain HTTP")
	}
	if !fastComConfig(false).PlainHTTP {
		t.Fatal("a CPU without AES instructions measures over TLS (the Pi 4 reached 292 of ~930 Mbit/s)")
	}
}
