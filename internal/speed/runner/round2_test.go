package runner

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/ipc"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// Round 2 B1: after a restart an uncapped link runs as before (unlimited); a person's run on a
// capped link is not held.
func TestUnknownUsageOnlyHoldsCappedRuns(t *testing.T) {
	f := newFixture(t)
	f.store.real = true // a store opened now: the period began before it
	if s := f.runOne(false); s.Status != "ok" || !f.eng.calls()[0].Budget.Unlimited {
		t.Fatalf("uncapped: %+v", s)
	}
	f.edit(capConf(100))
	if v := f.person(); v.Rows[0].Status != "ok" || !f.eng.calls()[1].Budget.Unlimited {
		t.Errorf("person on a capped link: %+v", v)
	}
}

// Round 2 M1: with a link counter 7 % above the engine's payload, a run that spends its whole
// budget stays inside the cap.
func TestBudgetLeavesRoomForHeaders(t *testing.T) {
	f := newFixture(t)
	f.edit(capConf(100))
	_ = f.store.Store.AddUsage("wan0", 10_000_000)
	var engine uint64
	f.eng.set(func(_ context.Context, req speed.Request) speed.Result {
		r := okResult()
		engine = req.Budget.MaxBytes
		r.Usage = speed.Usage{BytesDown: engine}
		return r
	})
	f.links.seq = []uint64{0, 0}
	f.eng.mu.Lock()
	script := f.eng.script
	f.eng.script = func(ctx context.Context, req speed.Request) speed.Result {
		r := script(ctx, req)
		f.links.mu.Lock()
		f.links.seq = []uint64{0, engine * 107 / 100}
		f.links.mu.Unlock()
		return r
	}
	f.eng.mu.Unlock()
	f.runOne(false)
	u, _ := f.store.Store.UsageView()
	overshoot := overshootOf(planOf(f.settings().Iperf))
	if engine == 0 || uint64(u.Links[0].PeriodBytes)+overshoot > 100_000_000 { // #nosec G115 -- a count of the test, not negative
		t.Errorf("budget %d: the period holds %d B (+ %d B overshoot) against a cap of 100 MB", engine, u.Links[0].PeriodBytes, overshoot)
	}
}

// Round 2 M2: a declared fwa line or a metered link (PPP, modem) needs a decision; a USB
// Ethernet dongle (wired, not metered) does not.
func TestMeteredLinksNeedADecision(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.ISP.ConnectionType = "fwa" })
	if s := f.runOne(false); s.ReasonCode != "metered_undecided" {
		t.Errorf("declared fwa: %+v", s)
	}
	g := newFixture(t)
	g.links.metered = true
	if v := g.person(); v.Rows[0].ReasonCode != "metered_undecided" {
		t.Errorf("metered link: %+v", v)
	}
	h := newFixture(t)
	h.edit(func(c *speedconf.Settings) { c.ISP.ConnectionType = "fiber" })
	if v := h.person(); v.Rows[0].Status != "ok" {
		t.Errorf("a wired dongle on fiber: %+v", v)
	}
}

// Round 2 minor 4: a stop before the job's first server writes one aborted row.
func TestStopBeforeTheFirstServer(t *testing.T) {
	f := newFixture(t)
	settings := f.r.o.Settings
	calls := 0
	f.r.o.Settings = func() speedconf.Settings {
		calls++
		if calls == 2 { // execute's read, after Submit's
			f.r.Stop(0)
		}
		return settings()
	}
	v := f.person()
	if len(v.Rows) != 1 || v.Rows[0].ReasonCode != "cancelled" || !v.Rows[0].Stored || len(f.eng.calls()) != 0 {
		t.Errorf("job %+v, engine runs %d", v, len(f.eng.calls()))
	}
}

// Round 2 minor 5 (cycle bound): servers whose deadline would end past the 1,800 s bound are not
// started; the job says cycle_time.
func TestCycleBound(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) {
		c.Iperf.Duration = 60 // a deadline of 246 s per server
		c.Iperf.ExtraServers = []string{"192.0.2.11:5201", "192.0.2.12:5201", "192.0.2.13:5201", "192.0.2.14:5201",
			"192.0.2.15:5201", "192.0.2.16:5201", "192.0.2.17:5201"}
	})
	f.eng.set(func(context.Context, speed.Request) speed.Result {
		f.clk.Advance(240 * time.Second) // each run takes 240 s
		return okResult()
	})
	v := f.person()
	last := v.Rows[len(v.Rows)-1]
	if len(f.eng.calls()) != 7 || last.ReasonCode != "cycle_time" || last.Stored {
		t.Errorf("engine runs %d, rows %+v", len(f.eng.calls()), v.Rows)
	}
}

// Round 2 minor 5 (counter samples): the link's counter is read every 5 s while the engine runs,
// so a reset during the run loses only the bytes after the last sample.
func TestCounterSampledWhileRunning(t *testing.T) {
	f := newFixture(t)
	f.links.seq = []uint64{0, 1_000_000, 100, 200}
	f.eng.set(func(context.Context, speed.Request) speed.Result {
		for n := 2; n <= 3; n++ {
			if err := f.clk.BlockUntilPending(2, 0); err != nil { // the deadline and the sampler's ticker
				t.Error(err)
			}
			f.clk.Advance(sampleEvery)
			eventually(t, "a sample", func() bool { return f.links.readCount() >= n })
		}
		r := okResult()
		r.Usage = speed.Usage{BytesDown: 1000}
		return r
	})
	f.person()
	var raw struct{ Runner rawRunner }
	_ = json.Unmarshal([]byte(str(f.rows()[0].RawJSON)), &raw)
	if adds := f.store.adds(); len(adds) != 1 || adds[0] != 1_000_100 || raw.Runner.CounterResets != 1 {
		t.Errorf("usage %v, runner %+v", adds, raw.Runner)
	}
}

// Round 2 minor 3, minor 5 (cap-note key): cap skip rows are throttled per link, reason and class.
func TestCapNoteKey(t *testing.T) {
	keys := map[string]bool{}
	for _, l := range []string{"wan0", "wwan0"} {
		for _, r := range []speed.Reason{"cap_reached", "daily_limit_reached"} {
			for _, o := range []int{0, 1} {
				keys[capNoteKey(l, r, originOf(o))] = true
			}
		}
	}
	if len(keys) != 8 {
		t.Errorf("%d keys for 8 cases", len(keys))
	}
	f := newFixture(t)
	f.edit(capConf(1))
	_ = f.store.Store.AddUsage("wan0", 2_000_000)
	f.runOne(false)
	f.person() // a person's run is unlimited: not a cap row
	if n := len(f.rows()); n != 2 {
		t.Errorf("%d rows", n)
	}
}

func originOf(i int) budget.Origin { return budget.Origin(i) }

// Round 2 M3: the three verbs carry their own answer limit, the same for server and client.
func TestVerbAnswerTimeouts(t *testing.T) {
	f := newFixture(t)
	for _, v := range f.r.Verbs(ipc.Callers{Components: []string{"priv"}}) {
		if v.Spec.AnswerTimeout != 15*time.Second {
			t.Errorf("%s: %v", v.Spec.Name, v.Spec.AnswerTimeout)
		}
	}
	for _, s := range Specs(ipc.Callers{}) {
		if s.AnswerTimeout != AnswerTimeout {
			t.Errorf("%s: %v", s.Name, s.AnswerTimeout)
		}
	}
}
