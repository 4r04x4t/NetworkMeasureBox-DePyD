package routerd

import (
	"errors"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/minute"
	"nmb/internal/probe/sock"
	"nmb/internal/statefile"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// The router daemon with its probe (package M-01, router addendum): the ICMP fake as the echo
// socket, on the bed's FakeClock.

var (
	probeA = netip.MustParseAddr("192.0.2.1")
	probeB = netip.MustParseAddr("198.51.100.7")
)

// probeBed is a daemon bed with a probe.
type probeBed struct {
	*bed
	r    *fakeicmp.Responder
	eng  chan *engine.Engine
	e    *engine.Engine
	data string // the stick's folder
	cfg  *ProbeConfig
	// limit is the bed's one real deadline for its waits (one per wait would keep a timer and
	// a cleanup per step until the test ends).
	limit    <-chan struct{}
	limitFor time.Duration
}

func newProbeBed(t *testing.T, script fakeicmp.Script) *probeBed {
	t.Helper()
	b := &probeBed{bed: newBed(t), eng: make(chan *engine.Engine, 1)}
	b.r = fakeicmp.New(b.clk, echo.V4, 256, script)
	persist, err := host.Layout(t).Dir(host.RootPersist)
	if err != nil {
		t.Fatal(err)
	}
	b.data = filepath.Join(persist, "nmb")
	b.cfg = &ProbeConfig{Targets: []netip.Addr{probeA, probeB}, Interval: 500 * time.Millisecond,
		Open:   func(echo.Family, clock.Clock) (engine.Conn, error) { return b.r, nil },
		Random: func(p []byte) error { copy(p, "nmbnonce"); return nil },
		Data: DataPlace{Path: b.data, Rule: statefile.DirRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o700, Persistent: true},
			File: statefile.FileRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o700, MaxBytes: 15 << 10}},
		started: func(e *engine.Engine) { b.eng <- e }}
	return b
}

func (b *probeBed) startProbe() <-chan int {
	b.t.Helper()
	d := b.deps()
	d.Probe = b.cfg
	done := b.launch(d)
	select {
	case b.e = <-b.eng:
	case <-b.deadline():
		b.t.Fatalf("the probe did not start (stdout %s)", b.out.String())
	}
	// not waitCount: its deadline of waitLimit would outlive this wait and end a long test
	for !strings.Contains(b.out.String(), `"event":"probe_start"`) {
		select {
		case <-b.deadline():
			b.t.Fatalf("no probe_start line (stdout %s)", b.out.String())
		default:
			runtime.Gosched()
		}
	}
	return done
}

// advance moves the clock by d in steps, delivers the fake's replies after each step, and waits
// until the engine has taken every reply that was due (its reading accounts for every request
// but the ones still in flight).
func (b *probeBed) advance(d, step time.Duration) {
	b.t.Helper()
	for done := time.Duration(0); done < d; done += step {
		b.clk.Advance(step)
		b.settle()
		b.r.Deliver()
		b.settle()
	}
}

// settle waits until the engine is idle: every request the fake saw that has no reply waiting
// is answered or lost in its reading, and its timer is armed again.
func (b *probeBed) settle() {
	b.t.Helper()
	for !b.idle() {
		select {
		case <-b.deadline():
			snap := b.e.Stats().Snapshot()
			_, inFlight := b.r.NextDue()
			b.t.Fatalf("the engine never took what was due: %d requests, in flight %v, reading %+v", len(b.r.Requests()), inFlight, snap)
		default:
			runtime.Gosched()
		}
	}
	if err := b.clk.BlockUntilPending(2, waitLimit); err != nil {
		b.t.Fatal(err)
	}
}

// deadline is the bed's one real deadline (limitFor, or hangLimit).
func (b *probeBed) deadline() <-chan struct{} {
	if b.limit == nil {
		b.limit = tier.RealDeadline(b.t, max(b.limitFor, hangLimit)).Done()
	}
	return b.limit
}

// idle: the engine's reading accounts for every request the fake saw but those whose reply is
// still to come. (A request timed before the test moved the clock and sent after it still gets
// its reply after the fake's delay from its own send time: the fake reads it from the payload.)
func (b *probeBed) idle() bool {
	reqs := len(b.r.Requests())
	var got int
	for _, t := range b.e.Stats().Snapshot().Targets {
		got += int(t.Answered + t.LostTimeout) // #nosec G115 -- counts of one test run
	}
	_, inFlight := b.r.NextDue()
	// (the requests of 2 s can be without their reply: four per target at the bed's 500 ms)
	return got == reqs || inFlight && got >= reqs-len(b.cfg.Targets)*int(2*time.Second/b.cfg.Interval)
}

// Router addendum, T-M01-12 (wiring): the daemon measures: after its first full minute the RAM
// file holds the header and one line per target, the stick's hour file the same, the status
// record shows the latest minute of each target and where the minutes went, and the stop is
// clean.
func TestDaemonMeasures(t *testing.T) {
	b := newProbeBed(t, func(int, netip.Addr) fakeicmp.Behaviour { return fakeicmp.Behaviour{Delay: 20 * time.Millisecond} })
	if err := os.Mkdir(b.data, 0o700); err != nil {
		t.Fatal(err)
	}
	done := b.startProbe()
	// started at 10:00:00.123: both minutes have their 120 requests; each is finished
	// 1.6 s after its end
	b.advance(2*time.Minute+5*time.Second, 10*time.Millisecond)
	b.checkFiles()
	b.checkStatus()
	if code := b.stopProbe(done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	ev := events(b.lines())
	for _, want := range []string{"probe_start", "probe_socket_open", "probe_first_minute", "probe_store", "component_stop"} {
		if !strings.Contains(strings.Join(ev, " "), want) {
			t.Errorf("no %s line in %v", want, ev)
		}
	}
	if !b.r.Closed() {
		t.Error("the echo socket was not closed at the stop")
	}
}

// checkFiles: the RAM file holds the header and the two minutes of both targets, and the stick's
// hour file the same.
func (b *probeBed) checkFiles() {
	t := b.t
	t.Helper()
	// the recorder writes on its own goroutine, after the engine finished the minute
	b.eventually("both minutes in the RAM file and on the stick", func() bool {
		ram, err1 := os.ReadFile(filepath.Join(b.dir, ramFileName))           // #nosec G304 -- the test's folder
		usb, err2 := os.ReadFile(filepath.Join(b.data, "pm-20261120T10.txt")) // #nosec G304 -- the test's folder
		return err1 == nil && err2 == nil && strings.Count(string(ram), "\n") >= 5 && strings.Count(string(usb), "\n") >= 5
	})
	ram := string(readFile(t, filepath.Join(b.dir, ramFileName)))
	lines := strings.Split(strings.TrimSuffix(ram, "\n"), "\n")
	if len(lines) != 5 || lines[0] != minute.Header {
		t.Fatalf("RAM file:\n%s", ram)
	}
	full := "1795168860 192.0.2.1 120 0 0 0 0 0 20000 20000 20000 20000 0 0"
	if lines[3] != full {
		t.Fatalf("second minute of the first target %q, want %q", lines[3], full)
	}
	usb := string(readFile(t, filepath.Join(b.data, "pm-20261120T10.txt")))
	if usb != ram {
		t.Fatalf("stick's file:\n%s\nRAM file:\n%s", usb, ram)
	}
}

// checkStatus: the record shows the latest minute of each target, the place of the files and
// the state ok, and the plain answer has the second target's line.
func (b *probeBed) checkStatus() {
	t := b.t
	t.Helper()
	a := b.probeTick()
	d := a.details()
	// the details are renewed every third tick: the latest minute there may be the first
	if d["probe"] != "ok" || d["probe_store"] != "usb" || d["probe_minute"] != "2026-11-20T10:01:00Z" && d["probe_minute"] != "2026-11-20T10:00:00Z" ||
		d["probe_1"] != "192.0.2.1 sent 120 lost 0 rtt_us 20000/20000/20000/20000 jitter_us 0 rfc3550_us 0" || a.Record["state"] != "ok" {
		t.Fatalf("details %v, state %v", d, a.Record["state"])
	}
	_, plain, _ := b.ask(false)
	if !strings.Contains(plain, "\nprobe_2: 198.51.100.7 sent 120 lost 0 rtt_us 20000/20000/20000/20000") {
		t.Fatalf("nmbd --status:\n%s", plain)
	}
}

// Device test 6 (the TP-Link without a WAN route): every send fails with ENETUNREACH. The
// requests are lost (KF-0025, brief 3.5) and the files and the status say why: the RAM file's
// rows have every loss in lost_unsendable, probe_<n>_why says nothing left the box, the errno
// code is in probe_send_error and in one log line.
func TestDaemonWithoutRoute(t *testing.T) {
	b := newProbeBed(t, func(int, netip.Addr) fakeicmp.Behaviour { return fakeicmp.Behaviour{SendErr: syscall.ENETUNREACH} })
	done := b.startProbe()
	b.advance(2*time.Minute+5*time.Second, 50*time.Millisecond)
	// nothing is in flight for the bed to wait for: wait for the second minute's rows instead
	var ram string
	b.eventually("two minutes in the RAM file", func() bool {
		data, err := os.ReadFile(filepath.Join(b.dir, ramFileName)) // #nosec G304 -- the test's folder
		ram = string(data)
		return err == nil && strings.Count(ram, "\n") >= 5
	})
	// (the bed does not wait for the engine's sends here, so a tick may be skipped: 11x or 120)
	row := regexp.MustCompile(`\n1795168860 192\.0\.2\.1 (1[12][0-9]) (1[12][0-9]) 0 (1[12][0-9]) 0 0 - - - - - -\n`).FindStringSubmatch(ram)
	if row == nil || row[1] != row[2] || row[2] != row[3] {
		t.Fatalf("RAM file:\n%s", ram)
	}
	d := b.tick().details()
	why, _ := d["probe_1_why"].(string)
	if p1, _ := d["probe_1"].(string); !strings.HasPrefix(p1, "192.0.2.1 sent 1") || !strings.Contains(why, "lost_timeout 0 lost_unsendable 1") ||
		!strings.HasSuffix(why, " nothing_left_the_box") || d["probe_send_error"] != "enetunreach" || d["probe_lost_unsendable"] == float64(0) {
		t.Fatalf("details %v", d)
	}
	if code := b.stopProbe(done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if line := lineOf(t, b.lines(), "probe_send_failed"); values(t, line)["errno"] != "enetunreach" {
		t.Fatalf("line %v", line)
	}
}

// Round 3, finding 1: every send fails locally (ENOBUFS; EPERM is line loss since FIX-eperm,
// KF-0510): no sample is made. The status is not ok:
// degraded, probe not_measuring with the error probe_not_measuring, the not-measured requests
// counted per target and in total, and one line each for the errno and for the state.
func TestDaemonNotMeasuring(t *testing.T) {
	b := newProbeBed(t, func(int, netip.Addr) fakeicmp.Behaviour { return fakeicmp.Behaviour{SendErr: syscall.ENOBUFS} })
	done := b.startProbe()
	b.advance(3*TickPeriod+time.Second, 50*time.Millisecond)
	var a answer
	b.eventually("the record shows not_measuring", func() bool {
		a = b.record()
		return a.details()["probe"] == stateNotMeasuring && a.Record["state"] == "degraded"
	})
	d := a.details()
	if tot, _ := d["probe_1_total"].(string); !strings.HasPrefix(tot, "sent 0 answered 0 lost_timeout 0 lost_unsendable 0 not_measured ") ||
		d["probe_not_measured"] == float64(0) || d["probe_send_error"] != "enobufs" {
		t.Fatalf("details %v", d)
	}
	errs, _ := a.Record["errors"].([]any)
	if len(errs) != 1 || eventsOf(errs)[0] != errProbeNotMeasuring {
		t.Fatalf("errors %v", errs)
	}
	b.checkNoRowWithoutSamples()
	if code := b.stopProbe(done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	ev := strings.Join(events(b.lines()), " ")
	if !strings.Contains(ev, "probe_send_failed") || !strings.Contains(ev, "probe_not_measuring") {
		t.Fatalf("events %s", ev)
	}
}

// Router addendum, T-M01-23 (REQ-TS-0075), T-M01-02: the group range refuses the socket: no
// sample, no minute file, the record degraded with probe_unavailable and the reason, one line.
func TestDaemonWithoutICMPSocket(t *testing.T) {
	b := newProbeBed(t, func(int, netip.Addr) fakeicmp.Behaviour { return fakeicmp.Behaviour{} })
	b.cfg.Open = func(echo.Family, clock.Clock) (engine.Conn, error) {
		return nil, errors.Join(sock.ErrNotPermitted, syscall.EACCES)
	}
	done := b.startProbe()
	b.eventually("the engine tried its socket", func() bool { return b.e.Stats().Snapshot().Sockets[0].Reason != "" })
	b.clk.Advance(TickPeriod)
	var a answer
	b.eventually("the record shows probe_unavailable", func() bool {
		a = b.record()
		return a.details()["probe"] == engine.ReasonNotPermitted && a.Record["state"] == "degraded"
	})
	if _, err := os.Stat(filepath.Join(b.dir, ramFileName)); !os.IsNotExist(err) {
		t.Fatalf("a minute file without a socket: %v", err)
	}
	errs, _ := a.Record["errors"].([]any)
	if len(errs) != 1 || !strings.Contains(strings.Join(eventsOf(errs), ""), errProbeUnavailable) {
		t.Fatalf("errors %v", errs)
	}
	if code := b.stopProbe(done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if line := lineOf(t, b.lines(), eventProbeUnavailable); values(t, line)["reason"] != engine.ReasonNotPermitted {
		t.Fatalf("line %v", line)
	}
}

func eventsOf(errs []any) []string {
	var out []string
	for _, e := range errs {
		if m, ok := e.(map[string]any); ok {
			out = append(out, m["code"].(string))
		}
	}
	return out
}

// stopProbe stops the daemon and moves the fake clock while it stops: the engine resolves its
// requests in flight on that clock (M-01 round 3).
func (b *probeBed) stopProbe(done <-chan int) int {
	b.t.Helper()
	b.stopc <- syscall.SIGTERM
	for {
		select {
		case code := <-done:
			return code
		case <-b.deadline():
			b.t.Fatal("the daemon did not stop")
			return -1
		default:
		}
		// only while the stop waits on the clock (DIAG-1: a step the daemon did not see eats its
		// share of the stop, and the stop line could be left without time)
		if b.clk.Pending() >= 3 && settled(b.clk, done) {
			b.clk.Advance(10 * time.Millisecond)
		}
		b.r.Deliver()
		runtime.Gosched()
	}
}

// Round 3, finding 9: a batch that holds the last minute of one hour and the first of the next
// goes to the two hours' files.
func TestRecorderSplitsAtTheHour(t *testing.T) {
	b := newProbeBed(t, nil)
	dir, err := b.folder().handles()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	if err := os.Mkdir(b.data, 0o700); err != nil {
		t.Fatal(err)
	}
	r := newRecorder(dir, b.folder().fileRule(), b.cfg.Data, b.cfg.Targets)
	last := minute.Summary{Minute: 29919539, Sent: 120, Lost: 120, LostTimeout: 120} // 10:59
	first := last
	first.Minute++ // 11:00
	r.write([]minute.Summary{last, first})
	h10 := string(readFile(t, filepath.Join(b.data, "pm-20261120T10.txt")))
	h11 := string(readFile(t, filepath.Join(b.data, "pm-20261120T11.txt")))
	if strings.Count(h10, "\n") != 2 || strings.Count(h11, "\n") != 2 || !strings.Contains(h11, "1795172400 ") {
		t.Fatalf("10:\n%s11:\n%s", h10, h11)
	}
}

// The recorder alone: without a stick the minutes stay in RAM (store ram, no error); a full
// hour file goes on in its second part; the RAM file never passes its bound.
func TestRecorderPartsAndBounds(t *testing.T) {
	b := newProbeBed(t, nil)
	dir, err := b.folder().handles()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	data := b.cfg.Data
	data.File.MaxBytes = 300
	r := newRecorder(dir, b.folder().fileRule(), data, b.cfg.Targets)
	s := minute.Summary{Minute: 29919486, Sent: 120, HasRTT: true, Min: 1, Avg: 2, Max: 3, P95: 3}
	r.write([]minute.Summary{s})
	if v := r.snapshot(); v.store != storeRAM || v.dataErrors != 0 || v.ramErrors != 0 {
		t.Fatalf("without a stick: %+v", v)
	}
	if err := os.Mkdir(b.data, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		s.Minute++
		r.write([]minute.Summary{s})
	}
	v := r.snapshot()
	part2, err := os.ReadFile(filepath.Join(b.data, "pm-20261120T10-2.txt")) // #nosec G304 -- the test's folder
	if v.store != storeUSB || v.dataErrors != 0 || err != nil || !strings.HasPrefix(string(part2), minute.Header+"\n") {
		t.Fatalf("parts: %+v, %v", v, err)
	}
	ram := readFile(t, filepath.Join(b.dir, ramFileName))
	if len(ram) > ramFileMax || !strings.HasPrefix(string(ram), minute.Header+"\n") || r.size+len(minute.Header)+1 > ramFileMax {
		t.Fatalf("RAM file of %d bytes", len(ram))
	}
}

// Router addendum, memory (the method of RT-1043b6, callheap_test.go): the daemon with its
// probe with the router's GOMAXPROCS and GOGC, four targets at 500 ms with immediate replies: the
// heap after a forced GC is the same after 5 and after 25 simulated minutes (within 64 KiB),
// and the probe's own share of the allocations (frames of nmb/internal/probe and the recorder)
// is logged per minute for the notes.
func TestProbeHeapFlat(t *testing.T) {
	tier.Need(t, tier.Unit)
	if raceEnabled {
		t.Skip("the race detector adds its own allocations")
	}
	// GOMAXPROCS 1 and GOGC 50; the 5 MiB limit is left off: this test process is far above it,
	// and with every allocation profiled the GC at each step would take the test's whole budget
	routerLimits(t, math.MaxInt64)
	// the per-function figures are a diagnosis, given with -v only: profiling every allocation
	// made this test take 7 minutes under qemu-mips-static, past go test's 10-minute bound
	profile := testing.Verbose()
	if profile {
		old := runtime.MemProfileRate
		runtime.MemProfileRate = 1
		t.Cleanup(func() { runtime.MemProfileRate = old })
	}
	b := newProbeBed(t, func(int, netip.Addr) fakeicmp.Behaviour { return fakeicmp.Behaviour{} })
	b.cfg.Targets = append(b.cfg.Targets, netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.2"))
	b.limitFor, b.hung = manyRunsLimit, tier.RealDeadline(t, manyRunsLimit).Done()
	done := b.startProbe()
	b.advance(5*time.Minute, 250*time.Millisecond)
	at5 := heapAfterGC()
	p0 := probeShare()
	// 20 minutes more on the PC; 8 under emulation (qemu-mips-static and the arm runs take
	// about 14 s of real time per bed minute, and the package must stay inside 10 minutes)
	minutes := 20
	if runtime.GOARCH != "amd64" {
		minutes = 8
	}
	b.advance(time.Duration(minutes)*time.Minute, 250*time.Millisecond)
	if profile {
		runtime.GC()
		p1, top := probeShareTop(map[string]int64{})
		t.Logf("allocations by probe function since the start: %v; probe allocations %d B per minute", top, (p1-p0)/int64(minutes))
	}
	atEnd := heapAfterGC()
	t.Logf("probe in the daemon: heap after GC %d B at minute 5, %d B at minute %d", at5, atEnd, 5+minutes)
	// the fake keeps every request it saw (about 64 B each, 4 x 120 a minute)
	if grow := int64(atEnd) - int64(at5) - int64(minutes)*4*120*96; grow > 64<<10 { // #nosec G115 -- heap profile byte counts of one test run, far below 2^63
		t.Errorf("heap after GC grew by %d B beyond the fake's record", grow)
	}
	if code := b.stopProbe(done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// probeShare sums the heap profile's allocations with a frame of the probe or the recorder.
func probeShare() int64 { n, _ := probeShareTop(nil); return n }

// probeShareTop is probeShare; with top it also gives the bytes per leaf-most probe function.
func probeShareTop(top map[string]int64) (int64, map[string]int64) {
	n, _ := runtime.MemProfile(nil, true)
	recs := make([]runtime.MemProfileRecord, n+64)
	n, _ = runtime.MemProfile(recs, true)
	var sum int64
	for _, r := range recs[:n] {
		if fn, ok := probeFrame(r.Stack()); ok {
			sum += r.AllocBytes
			if top != nil {
				top[fn] += r.AllocBytes
			}
		}
	}
	return sum, top
}

// probeFrame is the leaf-most frame of the probe or the recorder in a stack that has no frame of
// the tests or the test bed (the bed's own reads of the engine's reading are not the daemon's).
func probeFrame(pcs []uintptr) (string, bool) {
	frames := runtime.CallersFrames(pcs)
	found := ""
	for {
		f, more := frames.Next()
		fn := f.Function
		if strings.HasPrefix(fn, "nmb/internal/testbed/") || strings.Contains(fn, "_test.") || strings.Contains(fn, "probeBed") ||
			strings.Contains(fn, "(*bed)") || strings.HasPrefix(fn, "testing.") {
			return "", false
		}
		if found == "" && (strings.HasPrefix(fn, "nmb/internal/probe/") || strings.Contains(fn, "routerd.(*recorder)") ||
			strings.Contains(fn, "routerd.(*measure)")) {
			found = fn
		}
		if !more {
			return found, found != ""
		}
	}
}
