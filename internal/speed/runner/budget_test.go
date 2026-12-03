package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
)

// M04A-R8: the larger of the engine's bytes and the counter delta is counted; an unreadable
// counter leaves the engine's figure; a counting error changes nothing in the row.
func TestCounting(t *testing.T) {
	f := newFixture(t)
	f.links.step = 3_000_000 // two readings: a delta of 3 MB, more than the engine's 1.5 MB
	f.person()
	f.links.readErr = true
	f.person()
	f.store.addErr = errors.New("stick gone")
	v := f.person()
	adds := f.store.adds()
	if len(adds) != 3 || adds[0] != 3_000_000 || adds[1] != 1_500_000 || v.Rows[0].Status != "ok" {
		t.Errorf("adds %v, last %+v", adds, v.Rows[0])
	}
	var raw struct{ Runner rawRunner }
	_ = json.Unmarshal([]byte(str(f.rows()[1].RawJSON)), &raw)
	if raw.Runner.Counter != counterUnreadable || raw.Runner.CounterBytes != nil || *raw.Runner.CountedBytes != 1_500_000 {
		t.Errorf("runner member %+v", raw.Runner)
	}
	u, _ := f.store.UsageView()
	if u.DayBytes != 4_500_000 {
		t.Errorf("day bytes %d", u.DayBytes)
	}
}

// capConf sets a wired cap of mb.
func capConf(mb int64) func(*speedconf.Settings) {
	return func(c *speedconf.Settings) {
		c.DataCap.DecisionWired, c.DataCap.WiredMB = "cap", schema.OptInt{Value: mb, Set: true}
	}
}

// M04A-R9: a reached cap is a skipped row once per link and hour; the scheduled job never
// reaches the engine.
func TestCapReachedSkips(t *testing.T) {
	f := newFixture(t)
	f.edit(capConf(1))
	_ = f.store.Store.AddUsage("wan0", 2_000_000)
	f.edit(func(c *speedconf.Settings) { c.Speedtest.Iperf3IntervalMin = 20 })
	f.r.Start()
	f.advance(time.Minute)
	eventually(t, "the skip row", func() bool { return len(f.rows()) == 1 })
	f.advance(20 * time.Minute)
	eventually(t, "the second cycle", func() bool {
		_, ok := f.r.jobOf(2)
		return ok && f.r.Status().LastTS > testStart().Add(20*time.Minute).UnixMilli()
	})
	f.advance(20 * time.Minute)
	f.advance(20 * time.Minute)
	eventually(t, "a row an hour later", func() bool { return len(f.rows()) == 2 })
	for _, r := range f.rows() {
		if r.Status != "skipped_busy" || str(r.ReasonCode) != "cap_reached" || r.Trigger != "schedule" {
			t.Errorf("row %+v", r)
		}
	}
	if len(f.eng.calls()) != 0 {
		t.Errorf("the engine ran")
	}
}

// M04A-R9, D8: usage that cannot be trusted fails closed when a cap governs the run, and does
// not matter when none does.
func TestUsageUnreadableFailsClosed(t *testing.T) {
	f := newFixture(t)
	f.store.viewBad = true
	f.edit(capConf(100))
	if s := f.runOne(false); s.ReasonCode != "data_count_failed" || s.Status != statusSkipped {
		t.Errorf("capped: %+v", s)
	}
	g := newFixture(t)
	g.store.viewBad = true
	if s := g.runOne(false); s.Status != "ok" || !g.eng.calls()[0].Budget.Unlimited {
		t.Errorf("no cap: %+v", s)
	}
}

// M04A-R9: the engine gets the remaining amount less the overshoot.
func TestBudgetHandedToEngine(t *testing.T) {
	f := newFixture(t)
	f.edit(capConf(100))
	f.edit(func(c *speedconf.Settings) { c.Speedtest.DailyDataLimitMB = 50 })
	_ = f.store.Store.AddUsage("wan0", 10_000_000)
	f.runOne(false)
	b := f.eng.calls()[0].Budget
	want := (uint64(40_000_000) - overshootOf(planOf(f.settings().Iperf))) / 11 * 10
	if !b.Decided || b.Unlimited || b.MaxBytes != want {
		t.Errorf("budget %+v, want %d", b, want)
	}
}

// M04A-R10: a person's run is unlimited over a reached cap; only an undecided metered link holds it.
func TestPersonUnlimited(t *testing.T) {
	f := newFixture(t)
	f.edit(capConf(1))
	_ = f.store.Store.AddUsage("wan0", 2_000_000)
	f.person()
	if b := f.eng.calls()[0].Budget; !b.Unlimited {
		t.Errorf("budget %+v", b)
	}
	f.links.class = "usb"
	v := f.person()
	if v.Rows[0].ReasonCode != "metered_undecided" || !v.Rows[0].Stored || len(f.eng.calls()) != 1 {
		t.Errorf("usb undecided: %+v", v)
	}
}

// M04A-R11, R12, R13: a budget crossed after the window keeps the value; the status shows it and
// the CPU-limited mark.
func TestBudgetAfterWindowAndStatus(t *testing.T) {
	f := newFixture(t)
	f.eng.set(func(context.Context, speed.Request) speed.Result {
		r := okResult()
		r.RawJSON = []byte(`{"engine_version":"m09a.1","budget_exceeded_after_window":true}`)
		return r
	})
	f.person()
	r := f.rows()[0]
	st := f.r.Status()
	if r.Status != "ok" || r.DownBps == nil || !st.BudgetAfter || st.CPULimited == nil || !*st.CPULimited ||
		st.LastStatus != "ok" || st.LastDown == nil || *st.LastDown != 91_200_000 || st.Running {
		t.Errorf("row %+v status %+v", r, st)
	}
	if !strings.Contains(str(r.RawJSON), `"runner":{"class":"person"`) || !strings.Contains(str(r.RawJSON), `"budget_exceeded_after_window":true}`) {
		t.Errorf("raw %s", str(r.RawJSON))
	}
}

// M04A-R7, D5: no route or no class of the link: a link_missing row, the engine not run.
func TestLinkMissing(t *testing.T) {
	f := newFixture(t)
	f.links.routeErr = errors.New("no route")
	v := f.person()
	f.links.routeErr, f.links.classErr = nil, errors.New("no uevent")
	w := f.person()
	if v.Rows[0].ReasonCode != "link_missing" || w.Rows[0].ReasonCode != "link_missing" || len(f.eng.calls()) != 0 {
		t.Errorf("%+v %+v", v, w)
	}
}

// M04A-R2, D19: a server name is resolved once by the runner; without a resolver it is dns_failed.
func TestNames(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Iperf.TargetHost = "iperf.example" })
	if v := f.person(); v.Rows[0].ReasonCode != "dns_failed" || !v.Rows[0].Stored {
		t.Errorf("no resolver: %+v", v)
	}
	f.r.o.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("2001:db8::5")}, nil
	}
	f.person()
	if req := f.eng.calls()[0]; req.Target.Host != "2001:db8::5" {
		t.Errorf("target %+v", req.Target)
	}
	if r := f.rows()[1]; str(r.ServerHost) != "iperf.example" {
		t.Errorf("server_host %s", str(r.ServerHost))
	}
	// IPERF-RESOLVE: a failed lookup is stored as dns_failed and the engine is not called.
	f.r.o.Resolve = func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("nxdomain") }
	calls := len(f.eng.calls())
	if v := f.person(); v.Rows[0].ReasonCode != "dns_failed" || !v.Rows[0].Stored || len(f.eng.calls()) != calls {
		t.Errorf("failed lookup: %+v", v)
	}
}

// M04A-R7, D15: a record too long for one line keeps the runner member and drops the tries.
func TestLongRecordIsCut(t *testing.T) {
	f := newFixture(t)
	f.eng.set(func(context.Context, speed.Request) speed.Result {
		r := okResult()
		r.RawJSON = []byte(`{"engine_version":"m09a.1","tries":["` + strings.Repeat("x", 5000) + `"]}`)
		return r
	})
	f.person()
	raw := str(f.rows()[0].RawJSON)
	if strings.Contains(raw, "xxx") || !strings.Contains(raw, `"engine_tries_cut":true`) || !strings.Contains(raw, `"engine_version"`) {
		t.Errorf("raw %s", raw)
	}
}

// The job list keeps the newest finished jobs only.
func TestJobsAreTrimmed(t *testing.T) {
	f := newFixture(t)
	for range keptJobs + 3 {
		f.person()
	}
	if _, ok := f.r.jobOf(1); ok {
		t.Error("the oldest job is still kept")
	}
	if _, ok := f.r.jobOf(keptJobs + 3); !ok {
		t.Error("the newest job is gone")
	}
	lines, _ := f.r.TakeLog()
	if len(lines) == 0 || lines[0].Event != "speedtest_result" {
		t.Errorf("log %+v", lines)
	}
}
