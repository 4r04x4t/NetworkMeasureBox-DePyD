//go:build nmbprobe && !router

package fulld

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/engine"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
	tclock "nmb/internal/testbed/clock"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// The bed of the tests of measure_probe_test.go: one daemon of the full profile on a fake clock,
// the ICMP fake as its echo socket, folders of the test bed in the places of /run and /var/lib,
// and the waits that let the clock be stepped only when the daemon has acted on the step before.

const (
	testPid   = 4242
	hangLimit = 4 * time.Minute
	// stillSpins is how many turns the daemon gets, with nothing changing, before a step of
	// its stop.
	stillSpins = 2000
)

// countingConn is the ICMP fake as the daemon's echo socket; it counts the requests, so that
// the bed can ask for their number without copying the fake's list at every look.
type countingConn struct {
	*fakeicmp.Responder
	sends atomic.Int64
	// clk is the bed's clock; first is its time at the first request (the engine's first round,
	// from which its rounds are counted), set once.
	clk   clock.Clock
	once  sync.Once
	mu    sync.Mutex
	first clock.Mono
	began bool
}

func (c *countingConn) Send(b []byte, dst netip.Addr) error {
	c.once.Do(func() {
		c.mu.Lock()
		c.first, c.began = c.clk.Mono(), true
		c.mu.Unlock()
	})
	err := c.Responder.Send(b, dst)
	c.sends.Add(1)
	return err
}

// due is how many requests the engine owes by now: one to each target at its first round and
// at every interval after it; 0 before its first round.
func (c *countingConn) due(now clock.Mono, targets int64) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.began {
		return 0
	}
	return targets * (int64(now.Sub(c.first)/probeInterval) + 1)
}

// lockedBuf is the daemon's stdout: written by its writer goroutine, read by the test.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// fullBed is one daemon of the full profile on a fake clock, with the ICMP fake as its echo
// socket and folders of the test bed in the places of /run and /var/lib.
type fullBed struct {
	t      *testing.T
	clk    *watchClock
	r      *countingConn
	p      Places
	out    *lockedBuf
	errOut *lockedBuf
	stop   chan os.Signal
	limit  <-chan struct{}
	// openErr, when set, is what opening the echo socket answers instead of the fake.
	openErr error
	// stopping: the stop signal was sent; the engine owes no round any more.
	stopping bool
}

func newFullBed(t *testing.T) *fullBed {
	t.Helper()
	fake := tclock.New(time.Date(2026, 11, 20, 10, 0, 0, 123_000_000, time.UTC), nil)
	b := &fullBed{t: t, clk: &watchClock{FakeClock: fake, timers: map[*watchTimer]armed{}, tickers: map[*watchTicker]clock.Mono{}, read: map[int64]clock.Mono{}},
		out: &lockedBuf{}, errOut: &lockedBuf{}, stop: make(chan os.Signal, 4), p: testPlaces(t)}
	b.r = &countingConn{clk: fake, Responder: fakeicmp.New(fake, echo.V4, 256, func(int, netip.Addr) fakeicmp.Behaviour {
		return fakeicmp.Behaviour{Delay: 20 * time.Millisecond}
	})}
	b.limit = tier.RealDeadline(t, hangLimit).Done()
	return b
}

// deps are the product's Deps on the bed's places, with the clock, the stop channel and the
// echo socket of the bed; descriptor 2 of the test binary is left alone.
func (b *fullBed) deps() routerd.Deps {
	d := Deps(b.p, b.out, b.errOut)
	d.Clock, d.Stop, d.Pid, d.Redirect = b.clk, b.stop, testPid, nil
	d.Probe.Open = func(echo.Family, clock.Clock) (engine.Conn, error) {
		if b.openErr != nil {
			return nil, b.openErr
		}
		return b.r, nil
	}
	d.Probe.Random = func(p []byte) error { copy(p, "nmbnonce"); return nil }
	return d
}

func (b *fullBed) launch() <-chan int { return b.launchWith(b.deps) }

// launchWith starts the daemon on the Deps deps gives (the bed's, edited by a test).
func (b *fullBed) launchWith(deps func() routerd.Deps) <-chan int {
	done := make(chan int, 1)
	d := deps()
	go func() { done <- routerd.RunUnfiltered(sandbox.Unsupported, d) }()
	b.waitFor("the probe's start line", func() bool { // (written whether or not the socket opens)
		return len(done) > 0 || strings.Contains(b.out.String(), `"event":"probe_start"`)
	})
	if len(done) > 0 {
		b.t.Fatalf("the daemon ended at its start (stderr %s)", b.errOut.String())
	}
	return done
}

// waitFor yields until cond holds; the bed's one real deadline fails a hung test.
func (b *fullBed) waitFor(what string, cond func() bool) {
	b.t.Helper()
	for !cond() {
		select {
		case <-b.limit:
			b.t.Fatalf("%s never came: at %s, %d requests sent, %d timers or ticks owed, %d replies waiting (stdout %s, stderr %s)", what,
				b.clk.Wall().Format(time.RFC3339Nano), b.r.sends.Load(), b.clk.waiting(), len(b.r.Packets()), b.out.String(), b.errOut.String())
		default:
			runtime.Gosched()
		}
	}
}

// settle waits until the daemon has taken what the step gave it: no reply waits in the fake's
// channel, the round of requests is whole (one to each target) and no timer of the daemon is
// waiting (watchClock.waiting): the probe engine arms its one timer again after everything it
// does, so it has acted on the present time, and the clock is stepped only then (brief 7).
// Every timer the daemon lets fire is armed again or stopped by its owner; one that were not
// would hold the bed until its real deadline fails the test. And the engine has sent every round
// that is due by now (countingConn.due): a timer armed for a wait that was worked out before the
// last step is late by that step, and the bed does not step on over a round that is owed. (At a
// stop the engine sends no round any more.)
func (b *fullBed) settle() {
	b.t.Helper()
	targets := int64(len(Targets()))
	b.waitFor("a quiet daemon", func() bool {
		n := b.r.sends.Load()
		return len(b.r.Packets()) == 0 && n%targets == 0 && (b.stopping || n >= b.r.due(b.clk.Mono(), targets)) && b.clk.waiting() == 0
	})
}

// advance moves the clock by d in steps and delivers the fake's replies after each.
func (b *fullBed) advance(d, step time.Duration) {
	b.t.Helper()
	for done := time.Duration(0); done < d; done += step {
		b.clk.Advance(step)
		b.settle()
		b.deliver()
	}
}

// deliver hands the engine the replies that are due and waits until it has dealt with each: the
// engine arms its timer again after every reply it takes, with a wait it works out from the
// clock just before. A step of the clock between the two would make that timer late by the
// step; so the bed steps on only when the timer was armed once for each reply.
func (b *fullBed) deliver() {
	b.t.Helper()
	before := b.clk.resets.Load()
	n := int64(b.r.Deliver())
	b.waitFor("the engine to take its replies", func() bool { return b.clk.resets.Load() >= before+n })
	b.settle()
}

// halt stops the daemon and moves the clock while its stop waits on it: the engine resolves its
// requests in flight on that clock. The parts of a stop end in real time (a goroutine returns, a
// server closes) while the daemon bounds each wait on its clock, so a step is taken only when
// the daemon took the stop signal, is back in its waits, stayed still (stopStill) and needs the
// clock (stopNeedsTime): a step the daemon did not see eats its share of the stop.
func (b *fullBed) halt(done <-chan int) int {
	b.t.Helper()
	b.stopping = true
	b.stop <- syscall.SIGTERM
	b.waitFor("the daemon to take the stop signal", func() bool { return len(b.stop) == 0 })
	b.clk.loopGone.Store(true)
	for {
		b.r.Deliver() // (the engine that stops may be gone: its replies are not waited for)
		b.settle()
		still := b.stopStill(done)
		select {
		case code := <-done:
			return code
		case <-b.limit:
			b.t.Fatal("the daemon did not stop")
			return -1
		default:
		}
		if still && b.stopNeedsTime() {
			b.clk.Advance(10 * time.Millisecond)
		}
	}
}

// stopNeedsTime: the stop waits for the clock. While the engine is still there (its socket is
// open) it needs the clock only for replies that are still to come; with none in flight it has
// all it needs and only has to get its turn, however long the machine makes it wait for one, so
// the clock stands still and the engine's share of the stop is not used up. Once the engine is
// gone, the rest of the daemon's stop is stepped.
func (b *fullBed) stopNeedsTime() bool {
	if b.r.Closed() || b.openErr != nil {
		return true
	}
	_, inFlight := b.r.NextDue()
	return inFlight
}

// stopStill: the clock's count of timers stayed the same over stillSpins yields of the processor
// and the daemon has not returned meanwhile (as internal/routerd's own stop tests wait): the
// goroutines that had work had their turn, and a step of the clock falls on a wait.
func (b *fullBed) stopStill(done <-chan int) bool {
	p := b.clk.Pending()
	for range stillSpins {
		runtime.Gosched()
		if len(done) > 0 || b.clk.Pending() != p {
			return false
		}
	}
	return true
}

// recordWhen gives the record once it shows what the test waits for. The daemon's loop renews
// the record at its ticks, on its own goroutine, some time after the clock passed them; so the
// bed asks, and while the record does not show it yet, moves the clock on by a tick, for
// maxTicks ticks at most. (A loop that the machine held up may also take two ticks in a row and
// say probe_not_measuring for one of them: no sample came between two looks at the same time.)
func (b *fullBed) recordWhen(what string, shows func(state any, codes []string, details map[string]any) bool) (any, []string, map[string]any) {
	b.t.Helper()
	const maxTicks = 12
	for tick := 0; ; tick++ {
		state, codes, details := b.record()
		if shows(state, codes, details) {
			return state, codes, details
		}
		if tick == maxTicks {
			b.t.Fatalf("the record never showed %s: state %v, errors %v, details %v", what, state, codes, details)
		}
		b.advance(routerd.TickPeriod, 10*time.Millisecond)
	}
}

// record asks the daemon for its status over the control socket, as nmbd --status --json does
// (on the bed's clock, so the record is fresh), and gives its state, the codes of its errors
// and its details.
func (b *fullBed) record() (state any, codes []string, details map[string]any) {
	b.t.Helper()
	var out, errOut bytes.Buffer
	d := StatusDeps(b.p, true, &out, &errOut)
	d.Clock, d.Boot = b.clk, nil
	code := routerd.StatusUnfiltered(d)
	var a struct {
		Known  bool           `json:"known"`
		Record map[string]any `json:"record"`
	}
	if err := json.Unmarshal(out.Bytes(), &a); err != nil || !a.Known {
		b.t.Fatalf("status: exit %d, %v, stdout %q, stderr %q", code, err, out.String(), errOut.String())
	}
	errs, _ := a.Record["errors"].([]any)
	for _, e := range errs {
		if m, ok := e.(map[string]any); ok {
			codes = append(codes, m["code"].(string))
		}
	}
	sort.Strings(codes)
	details, _ = a.Record["details"].(map[string]any)
	return a.Record["state"], codes, details
}

// testPlaces are the full profile's places on folders of the test bed, the test's user in the
// place of both root and nmbd.
func testPlaces(t *testing.T) Places {
	t.Helper()
	l := host.Layout(t)
	dir := func(root string) string {
		d, err := l.Dir(root)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid()) // #nosec G115 -- never negative on Linux
	p := Places{RunRoot: dir(host.RootRun), StateRoot: dir(host.RootState), ConfFolder: dir(host.RootConfig),
		WebLogin: filepath.Join(dir(host.RootConfig), "web-login"), RootUID: uid, UID: uid, GID: gid, Known: true}
	mkdirMode(t, filepath.Join(p.RunRoot, folderName), runMode)
	mkdirMode(t, filepath.Join(p.StateRoot, folderName), stateMode)
	return p
}

// mkdirMode makes a folder with exactly this mode, whatever the umask is.
func mkdirMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Mkdir(path, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}
