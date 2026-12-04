//go:build !router

package runner

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/general"
	"nmb/internal/speed/sched"
	"nmb/internal/speedstore"
	tclock "nmb/internal/testbed/clock"
)

// The engine set's tests (package M-04c, brief M-04c sections 3-6 and 11).

// overlap records how many engine runs are in flight at once.
type overlap struct{ now, most atomic.Int32 }

func (o *overlap) in() {
	n := o.now.Add(1)
	for m := o.most.Load(); n > m && !o.most.CompareAndSwap(m, n); m = o.most.Load() {
	}
}
func (o *overlap) out() { o.now.Add(-1) }

// httpEngine is a fake HTTP engine (LibreSpeed's shape: it picks its own server).
type httpEngine struct {
	mu     sync.Mutex
	reqs   []speed.Request
	ov     *overlap
	script func(ctx context.Context, req speed.Request) (speed.Result, error)
}

func (e *httpEngine) Code() string { return "librespeed" }

func (e *httpEngine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	e.mu.Lock()
	e.reqs = append(e.reqs, req)
	script, ov := e.script, e.ov
	e.mu.Unlock()
	if ov != nil {
		ov.in()
		defer ov.out()
	}
	if script != nil {
		return script(ctx, req)
	}
	r := okResult()
	r.ServerIP, r.Streams, r.Retrans = "", nil, nil
	r.RawJSON = []byte(`{"engine":"librespeed","ping_us":12000,"jitter_us":900,"client_ip":"203.0.113.7"}`)
	r.Usage = speed.Usage{BytesDown: 2_000_000, BytesUp: 1_000_000}
	return r, nil
}

func (e *httpEngine) calls() []speed.Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]speed.Request(nil), e.reqs...)
}

func (e *httpEngine) set(f func(ctx context.Context, req speed.Request) (speed.Result, error)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.script = f
}

// multi is a fixture whose runner holds iPerf3 and the fake LibreSpeed.
type multi struct {
	*fixture
	ls      *httpEngine
	makeErr atomic.Bool
	lookups []string
	lmu     sync.Mutex
}

const lsDeadline = 2 * time.Minute

func (m *multi) maker() EngineMaker {
	return EngineMaker{Code: "librespeed", Version: "m17.1",
		Make: func(speedconf.Settings) (speed.Engine, error) {
			if m.makeErr.Load() {
				return nil, errors.New("refused settings")
			}
			return m.ls, nil
		},
		Bounds: func(speedconf.Settings) (time.Duration, uint64) { return lsDeadline, 1 << 20 }}
}

// multiDefaults: scheduled, all, mixed librespeed and iperf3, every interval 0.
func multiDefaults(c *speedconf.Settings) {
	c.Speedtest.ScheduleMode = schema.SpeedtestScheduleModeScheduled
	c.Speedtest.AutomatedEngine = schema.SpeedtestAutomatedEngineAll
	c.Speedtest.MixedEngines = []string{"librespeed", "iperf3"}
	c.Speedtest.Iperf3IntervalMin, c.Speedtest.LibreSpeed.IntervalMin = 0, 0
}

func newMulti(t *testing.T, store *speedstore.Store, clk *tclock.FakeClock) *multi {
	t.Helper()
	if clk == nil {
		clk = tclock.New(testStart(), time.UTC)
	}
	if store == nil {
		st, err := speedstore.Open(speedstore.Options{Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		store = st
	}
	f := &fixture{t: t, clk: clk, eng: &fakeEngine{}, links: &fakeLinks{step: 100}, store: &testStore{Store: store},
		conf: defaults(t), line: "up", sync: true}
	multiDefaults(&f.conf)
	m := &multi{fixture: f, ls: &httpEngine{}}
	r, err := New(Options{Clock: clk, Engine: f.eng, GeneralOptions: GeneralOptions{Engines: []EngineMaker{m.maker()},
		Lookup: m.lookup}, EngineVersion: "m09a.1", Store: f.store, Settings: f.settings, Links: f.links,
		Dial: func(_ context.Context, network, addr string) (net.Conn, error) {
			return nil, errors.New("dial " + network + " " + addr)
		}, Line: f.lineState, Synced: f.synced, FirstDelay: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	t.Cleanup(r.Close)
	return m
}

func (m *multi) lookup(_ context.Context, network, host string) ([]netip.Addr, error) {
	m.lmu.Lock()
	m.lookups = append(m.lookups, network+" "+host)
	m.lmu.Unlock()
	return []netip.Addr{netip.MustParseAddr("2001:db8::30"), netip.MustParseAddr("192.0.2.30")}, nil
}

// engines are the engine column of the rows in order.
func engines(rows []speedstore.Row) string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Engine+":"+r.Status)
	}
	return strings.Join(out, ",")
}

// personEngine runs SubmitEngine to its end.
func (m *multi) personEngine(engine string) JobView {
	m.t.Helper()
	id, _, err := m.r.SubmitEngine(budget.OriginPerson, engine)
	if err != nil {
		m.t.Fatalf("SubmitEngine(%q): %v", engine, err)
	}
	return m.waitJob(id)
}

// R1: the set by code in run order; LibreSpeed before iPerf3.
func TestEngineSetByCode(t *testing.T) {
	m := newMulti(t, nil, nil)
	if got := strings.Join(m.r.Engines(), ","); got != "librespeed,iperf3" {
		t.Fatalf("set %s", got)
	}
}

// R1: duplicate or empty codes refuse New.
func TestDuplicateCodeRefused(t *testing.T) {
	m := newMulti(t, nil, nil)
	for name, set := range map[string][]EngineMaker{
		"dup":       {m.maker(), m.maker()},
		"iperf3":    {{Code: "iperf3", Make: m.maker().Make, Bounds: m.maker().Bounds}},
		"empty":     {{Code: "", Make: m.maker().Make, Bounds: m.maker().Bounds}},
		"no making": {{Code: "x"}},
	} {
		o := m.r.o
		o.Engines = set
		if _, err := New(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// R1: an engine that could not be made is out of the set, logged once; the others run.
func TestEngineMissingLeftOut(t *testing.T) {
	m := newMulti(t, nil, nil)
	o := m.r.o
	o.Engines, o.Missing = []EngineMaker{}, []string{"librespeed"}
	r, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.Start()
	r.evaluate()
	lines, _ := r.TakeLog()
	n := 0
	for _, l := range lines {
		if l.Event == "speed_engine_missing" {
			n++
		}
	}
	if n != 1 || strings.Join(r.Engines(), ",") != "iperf3" {
		t.Fatalf("%d missing lines, set %v", n, r.Engines())
	}
}

// R2: a scheduled job runs automated_engine alone.
func TestScheduledUsesAutomatedEngine(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.edit(func(c *speedconf.Settings) { c.Speedtest.AutomatedEngine = schema.SpeedtestAutomatedEngineLibrespeed })
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	if got := engines(m.rows()); got != "librespeed:ok" || len(m.eng.calls()) != 0 {
		t.Fatalf("rows %s, iperf3 runs %d", got, len(m.eng.calls()))
	}
}

// R2: scheduled all keeps only mixed_engines.
func TestScheduledAllUsesMixedEngines(t *testing.T) {
	for mixed, want := range map[string]string{"librespeed,iperf3": "librespeed:ok,iperf3:ok", "iperf3": "iperf3:ok",
		"librespeed,ookla": "librespeed:ok"} {
		m := newMulti(t, nil, nil)
		m.edit(func(c *speedconf.Settings) { c.Speedtest.MixedEngines = strings.Split(mixed, ",") })
		m.r.Start()
		m.pass(2*time.Minute, time.Minute)
		if got := engines(m.rows()); got != want {
			t.Errorf("%s: rows %s", mixed, got)
		}
	}
}

// R2, D2: an empty plan starts no job and writes no row.
func TestEmptyPlanNoRow(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.edit(func(c *speedconf.Settings) { c.Speedtest.MixedEngines = []string{"ookla"} })
	m.r.Start()
	m.pass(3*time.Hour, 5*time.Minute)
	if len(m.rows()) != 0 || len(m.ls.calls()) != 0 || len(m.eng.calls()) != 0 {
		t.Fatalf("rows %s", engines(m.rows()))
	}
	if st := m.r.Status(); st.Sched.State != sched.StateNotConfigured {
		t.Fatalf("state %s", st.Sched.State)
	}
}

// R3, Phase 0 (Python _engine_due): an engine runs when interval - 30 s passed since the
// cycle_ts of its newest row that is not skipped; a skipped row does not count.
func TestPerEngineIntervalFromCycleTS(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.edit(func(c *speedconf.Settings) {
		c.Speedtest.Iperf3IntervalMin = 30
		c.Speedtest.LibreSpeed.IntervalMin = 60
	})
	m.r.Start()
	m.pass(2*time.Minute, time.Minute) // first cycle: both
	m.pass(30*time.Minute, time.Minute)
	m.pass(30*time.Minute, time.Minute)
	got := engines(m.rows())
	if got != "librespeed:ok,iperf3:ok,iperf3:ok,librespeed:ok,iperf3:ok" {
		t.Fatalf("rows %s", got)
	}
	for _, v := range [][4]int64{{60, 0, 3_570_000, 1}, {60, 0, 3_569_999, 0}, {0, 0, 1, 1}} {
		if due := general.Due(v[0], v[1], true, v[2]); due != (v[3] == 1) {
			t.Errorf("Python _engine_due vector %v: %v", v, due)
		}
	}
}

// R3, D3: the cycle is the smallest plannable interval, 0 counted as an hour, at most an hour.
func TestCycleLengthRule(t *testing.T) {
	m := newMulti(t, nil, nil)
	for _, v := range []struct {
		ip, ls int64
		want   time.Duration
	}{{0, 0, time.Hour}, {30, 0, 30 * time.Minute}, {120, 45, 45 * time.Minute}, {120, 0, time.Hour}} {
		m.edit(func(c *speedconf.Settings) {
			c.Speedtest.Iperf3IntervalMin, c.Speedtest.LibreSpeed.IntervalMin = v.ip, v.ls
		})
		c := sched.Config{}
		conf := m.settings()
		m.r.generalConfig(&c, &conf)
		if c.Interval != v.want {
			t.Errorf("%d/%d: %v", v.ip, v.ls, c.Interval)
		}
	}
}

// R3, D4: the per-engine last runs are seeded from the store's newest rows at the start; a
// restart keeps an engine that ran recently from running again before its interval.
func TestLastRunSeededFromStore(t *testing.T) {
	clk := tclock.New(testStart(), time.UTC)
	st, err := speedstore.Open(speedstore.Options{Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	cyc := testStart().UnixMilli() - 10*60_000
	for _, r := range []speedstore.Row{{TS: cyc, CycleTS: &cyc, Trigger: "schedule", Status: "ok", Engine: "librespeed"},
		{TS: cyc + 5, Trigger: "schedule", Status: "skipped_busy", Engine: "iperf3", ReasonCode: ptr("busy")}} {
		if _, err := st.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	m := newMulti(t, st, clk)
	m.r.seedLast()
	if ms, ok := m.r.lastOf("librespeed"); !ok || ms != cyc {
		t.Fatalf("librespeed %d %v", ms, ok)
	}
	if _, ok := m.r.lastOf("iperf3"); ok {
		t.Fatal("a skipped row seeded iperf3")
	}
}

func TestRestartKeepsPerEngineDue(t *testing.T) {
	clk := tclock.New(testStart(), time.UTC)
	st, err := speedstore.Open(speedstore.Options{Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	cyc := testStart().UnixMilli() - 10*60_000
	if _, err := st.Append(speedstore.Row{TS: cyc, CycleTS: &cyc, Trigger: "schedule", Status: "ok", Engine: "librespeed"}); err != nil {
		t.Fatal(err)
	}
	m := newMulti(t, st, clk)
	m.edit(func(c *speedconf.Settings) { c.Speedtest.LibreSpeed.IntervalMin = 60 })
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	if got := engines(m.rows()[1:]); got != "iperf3:ok" {
		t.Fatalf("after restart %s", got)
	}
}

// R4: an HTTP engine runs once per job on the default route's link; no server target.
func TestHTTPEngineOneRunPerJob(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.edit(func(c *speedconf.Settings) { c.Iperf.ExtraServers = []string{"192.0.2.11:5201"} })
	m.personEngine("all")
	if n := len(m.ls.calls()); n != 1 {
		t.Fatalf("%d librespeed runs", n)
	}
	if req := m.ls.calls()[0]; req.Target.Host != "" || req.Link.Name != "wan0" || req.Trigger != speed.TriggerPerson {
		t.Fatalf("request %+v", req)
	}
	if len(m.eng.calls()) != 2 {
		t.Fatalf("iperf3 servers %d", len(m.eng.calls()))
	}
}

// R4: iPerf3 without a server is left out of a mixed run (no row).
func TestIperf3WithoutServerLeftOutOfMixed(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.edit(func(c *speedconf.Settings) { c.Iperf.TargetHost = "" })
	if got := engines(func() []speedstore.Row { m.personEngine("all"); return m.rows() }()); got != "librespeed:ok" {
		t.Fatalf("rows %s", got)
	}
	if _, _, err := m.r.SubmitEngine(budget.OriginPerson, "iperf3"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("iperf3 alone: %v", err)
	}
}

// R5: never two engines at once: schedule, person and web runs share the one lock.
func TestNoTwoEnginesAtOnce(t *testing.T) {
	m := newMulti(t, nil, nil)
	ov := &overlap{}
	m.ls.ov = ov
	m.eng.set(func(ctx context.Context, req speed.Request) speed.Result {
		ov.in()
		defer ov.out()
		return okResult()
	})
	m.r.Start()
	var ids []int64
	for _, o := range []budget.Origin{budget.OriginPerson, budget.OriginWeb, budget.OriginPerson} {
		id, _, err := m.r.SubmitEngine(o, "all")
		if err == nil {
			ids = append(ids, id)
		}
	}
	m.pass(2*time.Minute, 10*time.Second)
	for _, id := range ids {
		m.waitJob(id)
	}
	if ov.most.Load() != 1 {
		t.Fatalf("%d engines at once", ov.most.Load())
	}
}

// R5: a stop ends the job: the engine in flight is aborted, the later ones get no row.
func TestStopEndsJobAcrossEngines(t *testing.T) {
	m := newMulti(t, nil, nil)
	started := make(chan struct{})
	m.ls.set(func(ctx context.Context, _ speed.Request) (speed.Result, error) {
		close(started)
		<-ctx.Done()
		return speed.Result{Reason: speed.ReasonCancelled}, nil
	})
	id, _, err := m.r.SubmitEngine(budget.OriginPerson, "all")
	if err != nil {
		t.Fatal(err)
	}
	<-started
	m.r.Stop(id)
	v := m.waitJob(id)
	if got := engines(m.rows()); got != "librespeed:skipped_busy" || len(m.eng.calls()) != 0 || v.Outcome != outcomeSkipped {
		t.Fatalf("rows %s, iperf3 %d, %+v", got, len(m.eng.calls()), v)
	}
}

// R5: a person's job waits for a running mixed job in the same queue.
func TestPersonWaitsForMixedJob(t *testing.T) {
	m := newMulti(t, nil, nil)
	release := make(chan struct{})
	m.ls.set(func(context.Context, speed.Request) (speed.Result, error) {
		<-release
		return okResult(), nil
	})
	first, _, err := m.r.SubmitEngine(budget.OriginPerson, "all")
	if err != nil {
		t.Fatal(err)
	}
	second, waits, err := m.r.SubmitEngine(budget.OriginPerson, "iperf3")
	if err != nil || !waits {
		t.Fatalf("second: waits %v, %v", waits, err)
	}
	close(release)
	m.waitJob(first)
	m.waitJob(second)
	if got := engines(m.rows()); got != "librespeed:ok,iperf3:ok,iperf3:ok" {
		t.Fatalf("rows %s", got)
	}
}

// R6: SubmitEngine by code, all, "" (automated_engine), and a code not in the set.
func TestSubmitEngine(t *testing.T) {
	m := newMulti(t, nil, nil)
	for engine, want := range map[string]string{"librespeed": "librespeed:ok", "iperf3": "iperf3:ok",
		"all": "librespeed:ok,iperf3:ok", "": "librespeed:ok,iperf3:ok"} {
		before := len(m.rows())
		m.personEngine(engine)
		if got := engines(m.rows()[before:]); got != want {
			t.Errorf("%q: %s", engine, got)
		}
	}
	for _, engine := range []string{"ookla", "rtr", "cloudflare", "x"} {
		if _, _, err := m.r.SubmitEngine(budget.OriginPerson, engine); !errors.Is(err, ErrEngineMissing) {
			t.Errorf("%s: %v", engine, err)
		}
	}
	m.edit(func(c *speedconf.Settings) { c.Speedtest.AutomatedEngine = schema.SpeedtestAutomatedEngineOokla })
	if _, _, err := m.r.SubmitEngine(budget.OriginPerson, ""); !errors.Is(err, ErrEngineMissing) {
		t.Errorf("automated ookla: %v", err)
	}
}

// R6 (minor): a person's "" with automated_engine all runs every engine: no mixed_engines, no
// interval filter.
func TestPersonAllNoFilters(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.edit(func(c *speedconf.Settings) {
		c.Speedtest.MixedEngines = []string{"ookla"}
		c.Speedtest.LibreSpeed.IntervalMin = 600
	})
	m.personEngine("")
	m.personEngine("")
	if got := engines(m.rows()); got != "librespeed:ok,iperf3:ok,librespeed:ok,iperf3:ok" {
		t.Fatalf("rows %s", got)
	}
}
