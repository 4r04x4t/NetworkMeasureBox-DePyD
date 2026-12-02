//go:build nmbprobe

package fulld

import (
	"bytes"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/minute"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
	tclock "nmb/internal/testbed/clock"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// The daemon body with the full profile's parts (REQ-RM-0001, measuring part; brief P-10a 7).
// Only a build with the tag nmbprobe can enter the body without the proof of the seccomp filter
// (routerd.RunUnfiltered), and internal/sandbox has no allow list for amd64, arm64 or arm yet
// (P-10a-1), so these tests carry that tag; without it the package's other tests run.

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
}

func (c *countingConn) Send(b []byte, dst netip.Addr) error {
	err := c.Responder.Send(b, dst)
	c.sends.Add(1)
	return err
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
}

func newFullBed(t *testing.T) *fullBed {
	t.Helper()
	fake := tclock.New(time.Date(2026, 11, 20, 10, 0, 0, 123_000_000, time.UTC), nil)
	b := &fullBed{t: t, clk: &watchClock{FakeClock: fake, timers: map[*watchTimer]armed{}},
		out: &lockedBuf{}, errOut: &lockedBuf{}, stop: make(chan os.Signal, 4), p: testPlaces(t)}
	b.r = &countingConn{Responder: fakeicmp.New(fake, echo.V4, 256, func(int, netip.Addr) fakeicmp.Behaviour {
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
	d.Probe.Open = func(echo.Family, clock.Clock) (engine.Conn, error) { return b.r, nil }
	d.Probe.Random = func(p []byte) error { copy(p, "nmbnonce"); return nil }
	return d
}

func (b *fullBed) launch() <-chan int {
	done := make(chan int, 1)
	d := b.deps()
	go func() { done <- routerd.RunUnfiltered(sandbox.Unsupported, d) }()
	b.waitFor("the probe's start line", func() bool {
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
			b.t.Fatalf("%s never came (stdout %s, stderr %s)", what, b.out.String(), b.errOut.String())
		default:
			runtime.Gosched()
		}
	}
}

// watchClock is the bed's FakeClock as the daemon sees it: it notes when each timer the daemon
// holds was armed and when it is due. A timer that is due and was armed before the clock's
// present time belongs to a goroutine that has not yet done what the last step asked of it.
type watchClock struct {
	*tclock.FakeClock
	mu     sync.Mutex
	timers map[*watchTimer]armed
}

// armed is one timer's last arming: when, and when it is due.
type armed struct{ at, due clock.Mono }

type watchTimer struct {
	clock.Timer
	w *watchClock
}

// Advance moves the clock. It holds the lock of the notes, so that a timer is never armed on
// the clock at one time and noted at another.
func (w *watchClock) Advance(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.FakeClock.Advance(d)
}

func (w *watchClock) NewTimer(d time.Duration) clock.Timer {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := &watchTimer{w: w, Timer: w.FakeClock.NewTimer(d)}
	w.note(t, d)
	return t
}

// note writes down the arming of t; the caller holds the lock.
func (w *watchClock) note(t *watchTimer, d time.Duration) {
	now := w.Mono()
	w.timers[t] = armed{at: now, due: now.Add(max(d, 0))}
}

func (t *watchTimer) Reset(d time.Duration) bool {
	t.w.mu.Lock()
	defer t.w.mu.Unlock()
	t.w.note(t, d)
	return t.Timer.Reset(d)
}

func (t *watchTimer) Stop() bool {
	t.w.mu.Lock()
	delete(t.w.timers, t)
	t.w.mu.Unlock()
	return t.Timer.Stop()
}

// waiting is how many of the daemon's timers are due and were armed before the present time:
// their owners have not acted on it yet. A timer armed at the present time with no wait left
// is not counted: its owner saw this time (the probe engine arms a wait of zero while a minute
// or an expiry is due at this very instant, until the clock moves).
func (w *watchClock) waiting() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	now, n := w.Mono(), 0
	for _, a := range w.timers {
		if !now.Before(a.due) && a.at.Before(now) {
			n++
		}
	}
	return n
}

// settle waits until the daemon has taken what the step gave it: no reply waits in the fake's
// channel, the round of requests is whole (one to each target) and no timer of the daemon is
// waiting (watchClock.waiting): the probe engine arms its one timer again after everything it
// does, so it has acted on the present time, and the clock is stepped only then (brief 7).
// Every timer the daemon lets fire is armed again or stopped by its owner; one that were not
// would hold the bed until its real deadline fails the test.
func (b *fullBed) settle() {
	b.t.Helper()
	targets := int64(len(Targets()))
	b.waitFor("a quiet daemon", func() bool {
		return len(b.r.Packets()) == 0 && b.r.sends.Load()%targets == 0 && b.clk.waiting() == 0
	})
}

// advance moves the clock by d in steps and delivers the fake's replies after each.
func (b *fullBed) advance(d, step time.Duration) {
	b.t.Helper()
	for done := time.Duration(0); done < d; done += step {
		b.clk.Advance(step)
		b.settle()
		b.r.Deliver()
		b.settle()
	}
}

// halt stops the daemon and moves the clock while its stop waits on it: the engine resolves its
// requests in flight on that clock. The parts of a stop end in real time (a goroutine returns, a
// server closes) while the daemon bounds each wait on its clock, so a step is taken only when
// the daemon took the stop signal, is back in its waits and stayed still (stopStill): a step the
// daemon did not see eats its share of the stop.
func (b *fullBed) halt(done <-chan int) int {
	b.t.Helper()
	b.stop <- syscall.SIGTERM
	b.waitFor("the daemon to take the stop signal", func() bool { return len(b.stop) == 0 })
	for {
		b.r.Deliver()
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
		if still {
			b.clk.Advance(10 * time.Millisecond)
		}
	}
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

// minuteRows are the rows of a minute file by target, after its header.
func minuteRows(t *testing.T, path string) map[string][][]string {
	t.Helper()
	raw, err := os.ReadFile(path) // #nosec G304 -- a file of the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if lines[0] != minute.Header {
		t.Fatalf("%s starts with %q, want the header %q", filepath.Base(path), lines[0], minute.Header)
	}
	rows := map[string][][]string{}
	for _, l := range lines[1:] {
		f := strings.Fields(l)
		if len(f) < 9 {
			t.Fatalf("row %q", l)
		}
		rows[f[1]] = append(rows[f[1]], f)
	}
	return rows
}

// REQ-RM-0001 (measuring part), REQ-AR-0048 (TestFullDaemonMeasures, brief 7): the daemon body
// with the full profile's Deps pings the four default targets, and after two minutes the minute
// file of the run folder is republished with the rows of every target, the state folder holds the
// same rows in the hour's file with mode 0600, the control socket and the markers are in the run
// folder, the web port stayed closed (no login), and the stop is clean. The second minute is a
// whole one: 120 requests to each target at 500 ms, none lost, every reply after the fake's 20 ms.
func TestFullDaemonMeasures(t *testing.T) {
	b := newFullBed(t)
	done := b.launch()
	b.advance(2*time.Minute+5*time.Second, 10*time.Millisecond)
	run, state := filepath.Join(b.p.RunRoot, folderName), filepath.Join(b.p.StateRoot, folderName)
	hour := filepath.Join(state, "pm-20261120T10.txt")
	b.waitFor("both minutes in the run folder and the state folder", func() bool {
		ram, err1 := os.ReadFile(filepath.Join(run, "probe.txt")) // #nosec G304 -- the test's folder
		disk, err2 := os.ReadFile(hour)                           // #nosec G304 -- the test's folder
		return err1 == nil && err2 == nil && strings.Count(string(ram), "\n") >= 9 && bytes.Equal(ram, disk)
	})
	rows := minuteRows(t, hour)
	if len(rows) != len(Targets()) {
		t.Fatalf("rows of %d targets, want %d: %v", len(rows), len(Targets()), rows)
	}
	for _, target := range Targets() {
		checkWholeMinute(t, target.String(), rows[target.String()])
	}
	if st, err := os.Stat(hour); err != nil || st.Mode().Perm() != stateFileMode {
		t.Errorf("the hour file: %v, mode %v, want %o", err, st.Mode().Perm(), stateFileMode)
	}
	if code := b.halt(done); code != routerd.ExitOK {
		t.Fatalf("exit %d (stderr %s)", code, b.errOut.String())
	}
	b.checkLinesAndStop(run)
}

// checkLinesAndStop: the daemon's lines show the start, the probe and the clean stop, the web
// port stayed closed, the run marker says clean and the echo socket is closed.
func (b *fullBed) checkLinesAndStop(run string) {
	t := b.t
	t.Helper()
	out := b.out.String()
	for _, want := range []string{`"event":"sandbox_state"`, `"state":"unsupported"`, `"event":"status_listen_ok"`,
		`"values":{"targets":4,"interval_ms":500}`, `"event":"probe_socket_open"`, `"event":"probe_first_minute"`, `"event":"component_stop"`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in the daemon's lines:\n%s", want, out)
		}
	}
	if strings.Contains(out, `"event":"web_listen`) || strings.Contains(out, `"stop_cut"`) {
		t.Errorf("the web port was opened without a login, or the stop was cut:\n%s", out)
	}
	marker, err := os.ReadFile(filepath.Join(run, "run.json")) // #nosec G304 -- the test's folder
	if err != nil || !strings.Contains(string(marker), `"stop":"clean"`) {
		t.Errorf("run marker %q, %v", marker, err)
	}
	if !b.r.Closed() {
		t.Errorf("the echo socket was not closed at the stop:\n%s", out[max(0, len(out)-1500):])
	}
}

// checkWholeMinute: the target's second row is the whole minute 10:01: 120 sent, none lost, and
// the fake's 20 ms as the least, median and greatest round trip.
func checkWholeMinute(t *testing.T, target string, rows [][]string) {
	t.Helper()
	const minuteStart = 1795168860 // 2026-11-20T10:01:00Z
	if len(rows) < 2 {
		t.Fatalf("%s: %d rows, want the first two minutes", target, len(rows))
	}
	r := rows[1]
	want := []string{strconv.Itoa(minuteStart), target, "120", "0", "0", "0", "0", "0", "20000", "20000", "20000", "20000"}
	if strings.Join(r[:len(want)], " ") != strings.Join(want, " ") {
		t.Errorf("%s: second minute %v, want it to begin %v", target, r, want)
	}
}

// REQ-RM-0001, run_dir_refused (brief 6, run-time detection): a run folder that is not the
// daemon's own with mode 0750 is refused with one line and exit code 1, and nothing is measured
// or written to the state folder.
func TestFullDaemonRefusesAForeignRunFolder(t *testing.T) {
	b := newFullBed(t)
	run := filepath.Join(b.p.RunRoot, folderName)
	if err := os.Chmod(run, 0o755); err != nil { // #nosec G302 -- the wrong mode is the test
		t.Fatal(err)
	}
	if code := routerd.RunUnfiltered(sandbox.Unsupported, b.deps()); code != routerd.ExitFailure {
		t.Fatalf("exit %d", code)
	}
	if got := b.errOut.String(); !strings.Contains(got, "run_dir_refused") || b.out.String() != "" {
		t.Fatalf("stderr %q, stdout %q", got, b.out.String())
	}
	entries, err := os.ReadDir(filepath.Join(b.p.StateRoot, folderName))
	if err != nil || len(entries) != 0 || b.r.sends.Load() != 0 {
		t.Fatalf("state folder %v (%v), requests %d", entries, err, b.r.sends.Load())
	}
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
