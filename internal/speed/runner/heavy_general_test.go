//go:build !router

package runner

import (
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/sched"
)

// OPENS-1 item 3: while another heavy job (OONI) runs, a due scheduled speed test is skipped as
// busy and the engine never runs; once it ended, the next due test runs. A person's test is not
// held by it, and Busy tells OONI's schedule that a speed test runs.
func TestHeavyJobHoldsSchedule(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Speedtest.Iperf3IntervalMin = 1 })
	var ooni atomic.Bool
	ooni.Store(true)
	f.r.SetHeavy(ooni.Load)
	f.r.Start()
	f.pass(time.Minute, time.Minute)
	if n := len(f.eng.calls()); n != 0 {
		t.Fatalf("a scheduled speed test ran beside OONI: %d engine runs", n)
	}
	if st := f.r.Status(); skipsOf(st, sched.HoldBusy) == 0 {
		t.Fatalf("no busy hold: %+v", st.Sched)
	}
	if f.r.Busy() {
		t.Fatal("Busy without a speed test")
	}
	ooni.Store(false)
	f.pass(time.Minute, time.Minute)
	if n := len(f.eng.calls()); n == 0 {
		t.Fatal("no scheduled speed test after OONI ended")
	}
}
