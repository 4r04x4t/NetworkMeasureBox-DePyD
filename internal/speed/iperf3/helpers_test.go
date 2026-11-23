package iperf3

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"net"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/client"
	"nmb/internal/speed/iperf3/fakeserver"
	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

const testIdentity = "NetworkMeasureBox/0.0.0-test"

// fakeTCPInfo is a sending stream's TCP_INFO in every test: 5 ms RTT, a window of 10 x 1448
// bytes, 3 retransmits.
func fakeTCPInfo(any) (client.TCPInfo, bool) {
	return client.TCPInfo{RTT: 5 * time.Millisecond, SndCwnd: 10, SndMSS: 1448, TotalRetrans: 3}, true
}

// seeded is a deterministic random source (tests only; the product passes kernrand.Read).
func seeded() func([]byte) error {
	var mu sync.Mutex
	r := rand.NewChaCha8([32]byte{1, 2, 3})
	return func(p []byte) error {
		mu.Lock()
		defer mu.Unlock()
		_, _ = r.Read(p)
		return nil
	}
}

// cpuStub is a process CPU time that grows by step at each reading.
type cpuStub struct {
	n    atomic.Int64
	step time.Duration
}

func (c *cpuStub) read() (time.Duration, bool) {
	return time.Duration(c.n.Add(1)-1) * c.step, true
}

func newEngine(t *testing.T, limits Limits, cpu *cpuStub) *Engine {
	t.Helper()
	if cpu == nil {
		cpu = &cpuStub{}
	}
	e, err := New(Deps{Random: seeded(), Version: testIdentity, CPUTime: cpu.read, CPUs: 1, TCPInfo: fakeTCPInfo}, limits)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return e
}

func startServer(t *testing.T) *fakeserver.Server {
	t.Helper()
	srv, err := fakeserver.Start()
	if err != nil {
		t.Fatalf("fake server: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv
}

// consecutiveServers starts n fake servers on consecutive loopback ports (a listed range).
func consecutiveServers(t *testing.T, n int) []*fakeserver.Server {
	t.Helper()
	for range 50 {
		base := 30000 + rand.IntN(30000) // #nosec G404 -- a test port, not a secret
		var got []*fakeserver.Server
		for i := range n {
			s, err := fakeserver.StartOn("127.0.0.1:" + strconv.Itoa(base+i))
			if err != nil {
				break
			}
			got = append(got, s)
		}
		if len(got) == n {
			for _, s := range got {
				t.Cleanup(s.Close)
			}
			return got
		}
		for _, s := range got {
			s.Close()
		}
	}
	t.Fatalf("no %d consecutive free loopback ports", n)
	return nil
}

func newClock() *clock.FakeClock {
	return clock.New(time.Date(2026, time.November, 23, 8, 0, 0, 0, time.UTC), nil)
}

func dialer() speed.DialFunc { return (&net.Dialer{}).DialContext }

func request(clk nmbclock.Clock, srv *fakeserver.Server, dir speed.Direction, streams int) speed.Request {
	return speed.Request{Dial: dialer(), Clock: clk, Trigger: speed.TriggerScheduled,
		Budget: speed.Budget{Decided: true, Unlimited: true},
		Target: speed.Target{Host: "127.0.0.1", Port: srv.Port()},
		Plan:   speed.Plan{Protocol: speed.ProtocolTCP, Streams: streams, Duration: time.Second, Direction: dir}}
}

// defaultNeed is the payload a test window must have moved before the driver ends it: one 64 KiB
// download preload, or as much upload.
const defaultNeed = 64 << 10

// runDriven runs the engine while moving the fake clock one second each time a goroutine
// sleeps on it (the running phase and the pauses of "both"), and returns the result.
func runDriven(t *testing.T, ctx context.Context, e *Engine, clk *clock.FakeClock, req speed.Request, srvs ...*fakeserver.Server) speed.Result {
	t.Helper()
	return runDrivenNeed(t, ctx, e, clk, req, defaultNeed, srvs...)
}

// runDrivenNeed is runDriven with the payload each test window must move first.
func runDrivenNeed(t *testing.T, ctx context.Context, e *Engine, clk *clock.FakeClock, req speed.Request, need uint64, srvs ...*fakeserver.Server) speed.Result {
	t.Helper()
	deadline := tier.RealDeadline(t, 60*time.Second)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(deadline, cancel)
	defer stop()
	d := newDriver(clk, &req, need, srvs...)
	done := make(chan speed.Result, 1)
	go func() {
		res, err := e.Run(ctx, req)
		if err != nil {
			t.Errorf("Run: %v", err)
		}
		done <- res
	}()
	for {
		select {
		case res := <-done:
			return res
		default:
		}
		d.step()
	}
}

// driver moves the fake clock for a run. In a test window it first waits until need payload
// bytes were read by a receiver: this side in a download (its Progress), the fake server in an
// upload (its count of the current test). A condition, not a time: the loopback path and Go's
// network poller run in real time, so the window holds data whatever the machine's load. The
// test's real deadline ends a run that never gets there.
type driver struct {
	clk  *clock.FakeClock
	need uint64
	recv atomic.Uint64
	srvs []*fakeserver.Server
}

// newDriver wires the request's Progress and Dial to the driver: every dial starts a new count
// (a try's control and streams connect before its window opens).
func newDriver(clk *clock.FakeClock, req *speed.Request, need uint64, srvs ...*fakeserver.Server) *driver {
	d := &driver{clk: clk, need: need, srvs: srvs}
	req.Progress = func(u speed.Usage) { d.recv.Store(u.BytesDown) }
	dial := req.Dial
	req.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		d.recv.Store(0)
		return dial(ctx, network, address)
	}
	return d
}

// step advances one second when a goroutine sleeps on the clock.
func (d *driver) step() {
	if d.clk.BlockUntilWaiters(1, 20*time.Millisecond) != nil {
		return
	}
	d.waitWindow()
	d.clk.Advance(time.Second)
	settle(d.clk)
}

// moved is the payload the receivers read in the current try.
func (d *driver) moved() uint64 {
	n := d.recv.Load()
	for _, s := range d.srvs {
		n += s.Moved()
	}
	return n
}

// pollEvery is how often waitWindow looks at the count again (through the bed's bounded
// real-time wait, BlockUntilWaiters with a count no test reaches).
const pollEvery = 2 * time.Millisecond

// waitWindow: while the client sleeps in a test window (its sleep and its run's deadline are
// both scheduled, a pause has only the sleep), wait until the try moved need bytes or the
// window ended by itself.
func (d *driver) waitWindow() {
	for d.clk.Pending() > 1 && d.clk.Waiters() > 0 && d.moved() < d.need {
		_ = d.clk.BlockUntilWaiters(1<<20, pollEvery)
	}
}

// settle gives a woken sleeper the chance to leave Sleep before the clock moves again: the fake
// counts a sleeper until its goroutine runs. A sleep that is still due later keeps its count;
// the bound only ends the wait for it.
func settle(clk *clock.FakeClock) {
	for i := 0; i < 2000 && clk.Waiters() > 0; i++ {
		runtime.Gosched()
	}
}

// decodeRecord parses the result's raw_json.
func decodeRecord(t *testing.T, res speed.Result) record {
	t.Helper()
	var rec record
	if err := json.Unmarshal(res.RawJSON, &rec); err != nil {
		t.Fatalf("raw_json: %v (%s)", err, res.RawJSON)
	}
	return rec
}

func i32(v int32) *int32 { return &v }

// noValues fails when a failed or stopped run carries a measured value (N3, KF-0070).
func noValues(t *testing.T, res speed.Result) {
	t.Helper()
	if res.DownBps != nil || res.UpBps != nil || res.Retrans != nil || res.UpLoadedMs != nil || res.TCPWindow != nil {
		t.Errorf("values on a run without a measurement: %+v", res)
	}
}
