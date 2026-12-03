package routerd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/redact"
	"nmb/internal/statefile"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

const (
	testPid = 4242
	// Real time, only to fail a hung test (qemu-user is slow): for one wait of the fake clock,
	// and for a whole test.
	waitLimit = 60 * time.Second
	hangLimit = 2 * time.Minute
)

// testStart is the wall time of the fake clock: a fixed instant, never the machine's.
func testStart() time.Time { return time.Date(2026, 11, 20, 10, 0, 0, 123_000_000, time.UTC) }

// syncBuf is stdout of the daemon under test: written by the daemon's writer goroutine, read
// by the test.
type syncBuf struct {
	mu      sync.Mutex
	b       bytes.Buffer
	changed chan struct{} // closed and replaced at every write
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
	return s.b.Write(p)
}

// count returns how often text is in the buffer, and a channel that is closed at the next write.
func (s *syncBuf) count(text string) (int, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed == nil {
		s.changed = make(chan struct{})
	}
	return strings.Count(s.b.String(), text), s.changed
}

// waitCount waits until text is in the output at least n times: the lines are written by the
// daemon's writer goroutine, after the loop made them.
func (b *bed) waitCount(text string, n int) {
	b.t.Helper()
	limit := tier.RealDeadline(b.t, waitLimit).Done()
	for {
		got, changed := b.out.count(text)
		if got >= n {
			return
		}
		select {
		case <-changed:
		case <-limit:
			b.t.Fatalf("%q is %d times in the output, want %d: %s", text, got, n, b.out.String())
			return
		}
	}
}

// lastStartLine is in the last line of every start: the status socket was made, or was not.
const lastStartLine = `"event":"status_listen_`

func (s *syncBuf) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b.Reset()
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// bed is one daemon under test: a fake clock, a throw-away run root of the test bed, a fake
// signal channel and buffers for stdout and stderr.
type bed struct {
	t      *testing.T
	clk    *tclock.FakeClock
	root   string // the run root
	dir    string // the daemon's folder below it
	uid    uint32
	out    *syncBuf
	errOut *syncBuf
	stopc  chan os.Signal // the stop signals (Deps.Stop)
	sig    chan os.Signal // the other signals (Deps.Signals)
	scrub  *redact.Scrubber
	// ops and clock replace the real system calls and the fake clock when a test sets them.
	ops   statefile.Ops
	clock clock.Clock
	hung  <-chan struct{} // closed when the test hangs (one real deadline per bed)
	speed SpeedDeps       // the speed foundation (speed_test.go); zero: left out
	// durable is the profile's durable place (durable_test.go); zero: the router's.
	durable Durable
}

// The scrubber of the tests is built once: building it is the slow part of a start under
// qemu-user.
var (
	scrubOnce   sync.Once
	scrubShared *redact.Scrubber
)

func sharedScrubber() *redact.Scrubber {
	scrubOnce.Do(func() {
		s, err := redact.BuildScrubber(redact.ProfileLog, nil)
		if err != nil {
			panic(err)
		}
		scrubShared = s
	})
	return scrubShared
}

// newBed makes the two-level run folder as the init script does (root 0755, folder 0750), owned
// by the test's user instead of root and nmb.
func newBed(t *testing.T) *bed {
	t.Helper()
	run, err := host.Layout(t).Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	b := newBedAt(t, filepath.Join(run, "root"))
	mkdirMode(t, b.root, 0o755)
	mkdirMode(t, b.dir, 0o750)
	return b
}

// newBedAt is a bed on a run root that exists already (one a child process shares).
func newBedAt(t *testing.T, root string) *bed {
	b := &bed{t: t, clk: tclock.New(testStart(), nil), root: root, uid: ownUID(),
		out: &syncBuf{}, errOut: &syncBuf{}, stopc: make(chan os.Signal, stopBuffer), sig: make(chan os.Signal, otherBuffer), scrub: sharedScrubber()}
	b.dir = filepath.Join(b.root, "nmbd")
	return b
}

// ownUID is the uid of the test's user.
func ownUID() uint32 {
	return uint32(os.Getuid()) // #nosec G115 -- a uid is never negative on Linux
}

// readFile reads a file of the test's own folders.
func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- a path below the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// writeFile writes a file of the test's own folders with exactly this mode.
func writeFile(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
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

func (b *bed) folder() Folder {
	return Folder{
		Root:     b.root,
		RootRule: statefile.DirRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o755},
		Name:     "nmbd",
		Rule:     statefile.DirRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o750},
		Ops:      b.ops,
	}
}

func (b *bed) deps() Deps {
	var c clock.Clock = b.clk
	if b.clock != nil {
		c = b.clock
	}
	return Deps{Clock: c, Folder: b.folder(), Stdout: b.out, Stderr: b.errOut, Stop: b.stopc, Signals: b.sig,
		Pid: testPid, sandbox: "installed", seccompDefault: "errno", Scrubber: b.scrub,
		Profile: "router", Peers: PeerTable{b.uid: RootComponent}, Memory: fixedMemory, Speed: b.speed, Durable: b.durable}
}

// fixedMemory is the memory reader of the tests: fixed figures, never the machine's.
func fixedMemory() Memory {
	return Memory{rssKB: known(4321), vmDataKB: known(9876), goSysKB: known(3456), goHeapKB: known(789),
		maxProcs: known(1), memLimitB: known(5 << 20), gcPercent: known(50)}
}

// start runs the daemon on its own goroutine and waits until it is in its loop (its ticker is
// scheduled on the fake clock) and its start lines are written.
func (b *bed) start() <-chan int {
	b.t.Helper()
	before, _ := b.out.count(lastStartLine)
	done := b.launch(b.deps())
	if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
		b.t.Fatalf("the daemon did not reach its loop: %v (stderr %q)", err, b.errOut.String())
	}
	b.waitCount(lastStartLine, before+1)
	return done
}

func (b *bed) launch(d Deps) <-chan int {
	done := make(chan int, 1)
	go func() { done <- runBody(d) }()
	return done
}

// wait returns the daemon's exit code; a daemon that does not return fails the test.
func (b *bed) wait(done <-chan int) int {
	b.t.Helper()
	if b.hung == nil {
		b.hung = tier.RealDeadline(b.t, hangLimit).Done()
	}
	select {
	case code := <-done:
		return code
	case <-b.hung:
		b.t.Fatal("the daemon did not return")
		return -1
	}
}

// stop sends a signal and returns the exit code. The clock does not move: a stop that waits
// for any time at all (the bound is StopBound) never returns here, and the test fails as hung.
func (b *bed) stop(done <-chan int, sig os.Signal) int {
	b.t.Helper()
	b.stopc <- sig
	return b.wait(done)
}

// manyRunsLimit is the real-time limit of a test of many runs (under qemu-user on a loaded
// machine a thousand starts take minutes). Such a test sets it as its bed's hang limit and
// uses quickRun, which waits for no line.
const manyRunsLimit = 15 * time.Minute

// quickRun is a whole run that stops as soon as it is in its loop: the stop signal waits in
// the channel. It returns when the run has ended, with every line of the run written.
func (b *bed) quickRun(d Deps) int {
	b.t.Helper()
	b.stopc <- syscall.SIGTERM
	code := b.wait(b.launch(d))
	select { // the signal of a run that ended before it took it
	case <-b.stopc:
	default:
	}
	return code
}

// runOnce is a whole run: start, clean stop.
func (b *bed) runOnce() int {
	b.t.Helper()
	return b.stop(b.start(), syscall.SIGTERM)
}

// lines returns the log lines written so far, each decoded; a line that is not one JSON object
// or is longer than the bound fails the test.
func (b *bed) lines() []map[string]any {
	b.t.Helper()
	return decodeLines(b.t, b.out.String())
}

func decodeLines(t *testing.T, text string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, raw := range strings.SplitAfter(text, "\n") {
		if raw == "" {
			continue
		}
		// 512: the bound of brief 3.2 as a number, not as the constant under test.
		if len(raw) > 512 || !strings.HasSuffix(raw, "\n") {
			t.Fatalf("line of %d bytes, or without its newline: %q", len(raw), raw)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("not a JSON object: %q: %v", raw, err)
		}
		out = append(out, m)
	}
	return out
}

// events returns the event of every line, in order.
func events(lines []map[string]any) []string {
	var out []string
	for _, l := range lines {
		ev, _ := l["event"].(string)
		out = append(out, ev)
	}
	return out
}

// lineOf returns the one line of an event; none or several fail the test.
func lineOf(t *testing.T, lines []map[string]any, event string) map[string]any {
	t.Helper()
	var found []map[string]any
	for _, l := range lines {
		if l["event"] == event {
			found = append(found, l)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d lines of event %s, want 1 (events %v)", len(found), event, events(lines))
	}
	return found[0]
}

// values returns the values object of a line.
func values(t *testing.T, line map[string]any) map[string]any {
	t.Helper()
	v, ok := line["values"].(map[string]any)
	if !ok {
		t.Fatalf("line without values: %v", line)
	}
	return v
}

// readMarker decodes a marker file of the daemon's folder.
func (b *bed) readMarker(name string) map[string]any {
	b.t.Helper()
	data := readFile(b.t, filepath.Join(b.dir, name))
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		b.t.Fatalf("%s: %q: %v", name, data, err)
	}
	return m
}

// tree lists every entry below the run root with its type and size, sorted.
func (b *bed) tree() []string {
	b.t.Helper()
	var out []string
	err := filepath.Walk(b.root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(b.root, path)
		out = append(out, rel+" "+info.Mode().String()+" "+sizeOf(info))
		return nil
	})
	if err != nil {
		b.t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func sizeOf(info os.FileInfo) string {
	if info.IsDir() {
		return "-"
	}
	return strconv.FormatInt(info.Size(), 10)
}

// bootOf is the 8-digit boot id of the fake clock's n-th reserved boot.
func bootOf(n uint32) string { return reserved.BootID(n)[:bootIDLen] }

// reservedBootID is that boot's whole id, as the kernel's file holds it.
func reservedBootID(n uint32) string { return reserved.BootID(n) }
