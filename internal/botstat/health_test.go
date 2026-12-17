package botstat

import (
	"math"
	"testing"
)

func TestHealthCheck(t *testing.T) {
	good := []Health{
		{},
		{CPUTempKnown: true, CPUTempC: 54.3, DiskKnown: true, DiskTotalMB: 30000, DiskFreeMB: 12000, DiskFreePct: 40.0, MinFreeMB: 512},
		{CPUTempKnown: true, CPUTempC: -10, MinFreeMB: 100000},
	}
	for _, g := range good {
		if !g.Check() {
			t.Errorf("refused valid health %+v", g)
		}
	}
	bad := []Health{
		{CPUTempKnown: true, CPUTempC: 200},
		{CPUTempKnown: true, CPUTempC: -100},
		{CPUTempC: math.NaN()},
		{DiskFreePct: math.Inf(1)},
		{DiskFreePct: -1},
		{DiskFreePct: 101},
		{DiskTotalMB: -1},
		{DiskFreeMB: -5},
		{MinFreeMB: 100001},
	}
	for _, b := range bad {
		if b.Check() {
			t.Errorf("accepted bad health %+v", b)
		}
	}
}
