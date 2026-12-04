//go:build !router

package runner

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// fakeBest is the best-server option: on or off, and the server its probe finds.
type fakeBest struct {
	on    atomic.Bool
	picks atomic.Int32
}

func (b *fakeBest) On() bool { return b.on.Load() }

func (b *fakeBest) Pick(context.Context) (string, uint16, bool) {
	b.picks.Add(1)
	return "198.51.100.7", 5201, true
}

func iperfOnly(c *speedconf.Settings) {
	c.Speedtest.AutomatedEngine = schema.SpeedtestAutomatedEngineIperf3
	c.Speedtest.Iperf3IntervalMin = 0
}

// MISC-A6: with the option on, a scheduled iPerf3 job starts at the best public server, also
// with no server configured; a person's run never probes.
func TestBestServerScheduled(t *testing.T) {
	m, _ := newAuto(t, Auto{})
	best := &fakeBest{}
	best.on.Store(true)
	m.r.o.Best = best
	m.edit(func(c *speedconf.Settings) { iperfOnly(c); c.Iperf.TargetHost = "" })
	m.eng.set(func(context.Context, speed.Request) speed.Result { return okResult() })
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	if got := hosts(m.eng.calls()); len(got) != 1 || got[0] != "198.51.100.7" || best.picks.Load() != 1 {
		t.Fatalf("scheduled servers %v, picks %d", got, best.picks.Load())
	}
}

// MISC-A6: with the option off, nothing is probed and the configured server runs; with no
// configured server the schedule plans no iPerf3 job.
func TestBestServerOff(t *testing.T) {
	m, _ := newAuto(t, Auto{})
	best := &fakeBest{}
	m.r.o.Best = best
	m.edit(iperfOnly)
	m.eng.set(func(context.Context, speed.Request) speed.Result { return okResult() })
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	if got := hosts(m.eng.calls()); len(got) != 1 || got[0] != testServer || best.picks.Load() != 0 {
		t.Fatalf("servers %v, picks %d", got, best.picks.Load())
	}
	conf := m.conf
	conf.Iperf.TargetHost = ""
	for _, c := range m.r.haveFor(&conf, budget.OriginScheduled) {
		if c == engineCode {
			t.Fatal("iPerf3 planned with no server and the option off")
		}
	}
}
