package runner

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speedstore"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

// testServer is a documentation address (RFC 5737): nothing is dialled, the engine is a fake.
const testServer = "192.0.2.10"

func testStart() time.Time { return time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC) }

// fakeEngine runs a script per call; the default measures both directions.
type fakeEngine struct {
	mu     sync.Mutex
	reqs   []speed.Request
	script func(ctx context.Context, req speed.Request) speed.Result
	err    error
	panics bool
}

func (e *fakeEngine) Code() string { return "iperf3" }

func (e *fakeEngine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	e.mu.Lock()
	e.reqs = append(e.reqs, req)
	script, err, panics := e.script, e.err, e.panics
	e.mu.Unlock()
	if panics {
		panic("engine panic")
	}
	if err != nil {
		return speed.Result{}, err
	}
	if script == nil {
		return okResult(), nil
	}
	return script(ctx, req), nil
}

func (e *fakeEngine) calls() []speed.Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]speed.Request(nil), e.reqs...)
}

func (e *fakeEngine) set(f func(ctx context.Context, req speed.Request) speed.Result) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.script = f
}

func f64(v float64) *float64 { return &v }

// okResult is a run that measured both directions.
func okResult() speed.Result {
	streams, ipv := 4, 4
	return speed.Result{DownBps: f64(91.2e6), UpBps: f64(40.4e6), Down: &speed.Outcome{Measured: true},
		Up: &speed.Outcome{Measured: true}, Streams: &streams, IPVersion: &ipv, ServerIP: testServer, ServerPort: 5201,
		Usage: speed.Usage{BytesDown: 1_000_000, BytesUp: 500_000}, CPU: speed.CPU{Known: true, Limited: true},
		RawJSON: []byte(`{"engine_version":"m09a.1","tries":[{"direction":"down"}]}`)}
}

// fakeLinks: one wired link "wan0" for both families; its counter grows by step per reading.
type fakeLinks struct {
	mu       sync.Mutex
	class    budget.Class
	metered  bool
	classErr error
	routeErr error
	counter  uint64
	step     uint64
	readErr  bool
	seq      []uint64 // when set: the readings in turn (the last one repeats)
	reads    int
}

func (l *fakeLinks) Route(int) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.routeErr != nil {
		return "", l.routeErr
	}
	return "wan0", nil
}

func (l *fakeLinks) Facts(string) (budget.Facts, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.classErr != nil {
		return budget.Facts{}, l.classErr
	}
	if l.class == "" {
		return budget.Facts{Class: budget.ClassWired, Metered: l.metered}, nil
	}
	return budget.Facts{Class: l.class, Metered: l.metered}, nil
}

func (l *fakeLinks) Bytes(string) (uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.readErr {
		return 0, errors.New("unreadable")
	}
	l.reads++
	if len(l.seq) > 0 {
		v := l.seq[min(l.reads, len(l.seq))-1]
		return v, nil
	}
	l.counter += l.step
	return l.counter, nil
}

func (l *fakeLinks) readCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reads
}

// testStore is the real memory store with a switch for an unreadable usage view.
type testStore struct {
	*speedstore.Store
	mu      sync.Mutex
	viewBad bool
	// real: the store's own trust; false (the default): its windows are whole, as for counters on
	// a stick or counted since the period began
	real      bool
	addErr    error
	usageAdds []int64
}

func (s *testStore) UsageView() (speedstore.Usage, speedstore.UsageTrust) {
	u, t := s.Store.UsageView()
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.viewBad:
		return u, speedstore.UsageTrust{Reason: speedstore.UntrustedStickRefused}
	case s.real:
		return u, t
	}
	return u, speedstore.UsageTrust{PeriodKnown: true, DayKnown: true}
}

func (s *testStore) AddUsage(link string, n int64) error {
	s.mu.Lock()
	s.usageAdds = append(s.usageAdds, n)
	err := s.addErr
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.Store.AddUsage(link, n)
}

func (s *testStore) adds() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int64(nil), s.usageAdds...)
}

// fixture is one runner on a fake clock.
type fixture struct {
	t     *testing.T
	clk   *tclock.FakeClock
	eng   *fakeEngine
	links *fakeLinks
	store *testStore
	mu    sync.Mutex
	conf  speedconf.Settings
	line  string // the line state the runner is told ("up" at first)
	sync  bool   // the clock's sync state the runner is told (true at first)
	limit <-chan struct{}
	setup func(link string) Setup // the setup reader's answer (package SETUPCOL); nil: not known
	// lineSeq, when set, is what the next askings of the line state are answered with.
	lineSeq []string
	r       *Runner
}

func (f *fixture) lineState() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.lineSeq) > 0 { // the answers in turn, then f.line
		s := f.lineSeq[0]
		f.lineSeq = f.lineSeq[1:]
		return s
	}
	return f.line
}

func (f *fixture) setLine(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.line = s
}

func (f *fixture) synced() (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sync, true
}

func (f *fixture) setSync(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sync = v
}

// defaults are speedconf's defaults (no file) with one server and a 3 s download.
func defaults(t *testing.T) speedconf.Settings {
	t.Helper()
	c := speedconf.Read(speedconf.Source{Folder: filepath.Join(t.TempDir(), "none")})
	c.Iperf.TargetHost = testServer
	c.Iperf.Duration = 3
	c.Iperf.AutoDirection = schema.IperfAutoDirectionBoth
	c.Iperf.AutomatedEnabled = true // the schedule is off by default (brief M-04b D1)
	c.Speedtest.ScheduleJitterPct = 0
	return c
}

func newFixture(t *testing.T) *fixture { return newFixtureWith(t, time.Minute, nil) }

// newFixtureWith: first replaces the first wait (0: the rule of brief M-04b R11); clk nil: a
// clock at testStart.
func newFixtureWith(t *testing.T, first time.Duration, clk *tclock.FakeClock) *fixture {
	t.Helper()
	if clk == nil {
		clk = tclock.New(testStart(), time.UTC)
	}
	st, err := speedstore.Open(speedstore.Options{Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, clk: clk, eng: &fakeEngine{}, links: &fakeLinks{step: 100}, store: &testStore{Store: st}, conf: defaults(t),
		line: "up", sync: true}
	r, err := New(Options{Clock: clk, Engine: f.eng, EngineVersion: "m09a.1", Store: f.store, Settings: f.settings,
		Links: f.links, Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no dial") },
		Line: f.lineState, Synced: f.synced, FirstDelay: first, Setup: f.readSetup})
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	t.Cleanup(r.Close)
	return f
}

func (f *fixture) settings() speedconf.Settings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conf
}

func (f *fixture) edit(fn func(*speedconf.Settings)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(&f.conf)
}

// eventually waits (bounded in real time) until cond holds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	limit := tier.RealDeadline(t, 10*time.Second).Done()
	for !cond() {
		select {
		case <-limit:
			t.Fatalf("never happened: %s", what)
		default:
			runtime.Gosched()
		}
	}
}

// person submits a person's run and waits for its end.
func (f *fixture) person() JobView {
	f.t.Helper()
	id, _, err := f.r.Submit()
	if err != nil {
		f.t.Fatalf("Submit: %v", err)
	}
	return f.waitJob(id)
}

func (f *fixture) waitJob(id int64) JobView {
	f.t.Helper()
	var v JobView
	eventually(f.t, "the job ends", func() bool {
		var ok bool
		v, ok = f.r.jobOf(id)
		return ok && v.State == jobDone
	})
	return v
}

// rows are the store's rows.
func (f *fixture) rows() []speedstore.Row {
	f.t.Helper()
	p, err := f.store.Rows(0, speedstore.MaxPageRows)
	if err != nil {
		f.t.Fatal(err)
	}
	return p.Rows
}

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// readSetup is the fixture's setup reader: f.setup, or nothing known.
func (f *fixture) readSetup(link string) Setup {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setup == nil {
		return Setup{}
	}
	return f.setup(link)
}
