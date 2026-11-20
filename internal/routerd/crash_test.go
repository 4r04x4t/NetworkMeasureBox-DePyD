package routerd

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nmb/internal/clock"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

// tokenShape is a text of a token's shape (masked by the scrubber of profile log without any
// key before it).
func tokenShape() string { return "ghp_" + strings.Repeat("a1B2", 9) }

// panicOps is a folder whose first system call panics with a value that holds a secret.
type panicOps struct{ *recOps }

func (panicOps) Open(string, int) (int, error) { panic("open broke, token=" + tokenShape()) }

// wallPanicClock panics whenever a line is stamped: every line, the panic line too.
type wallPanicClock struct{ clock.Clock }

func (wallPanicClock) Wall() time.Time { panic("wall clock broke, token=" + tokenShape()) }

// panicWriter is a stdout whose Write panics.
type panicWriter struct{}

func (panicWriter) Write([]byte) (int, error) { panic("stdout broke, token=" + tokenShape()) }

// B-R07, finding 9: a panic before there is a logger (opening the run folder), a panic inside
// the logger while it writes the panic line, and a panic of the writer goroutine each end the
// daemon with code 70 and the one fixed line on stderr. Nothing of the panic value leaves the
// process, nothing panics a second time (this test binary would die), and no line is on stdout.
func TestPanicWithoutAUsableLogger(t *testing.T) {
	cases := []struct {
		name  string
		setup func(b *bed, d *Deps)
	}{
		{"opening the run folder", func(_ *bed, d *Deps) { d.Folder.Ops = panicOps{newRecOps()} }},
		{"inside the logger", func(b *bed, d *Deps) { d.Clock = wallPanicClock{b.clk} }},
		{"in the writer goroutine", func(_ *bed, d *Deps) { d.Stdout = panicWriter{} }},
	}
	for _, c := range cases {
		b := newBed(t)
		d := b.deps()
		c.setup(b, &d)
		code := b.wait(b.launch(d))
		if code != 70 || b.errOut.String() != "nmbd: panic\n" {
			t.Errorf("%s: exit %d, stderr %q; want 70 and the fixed line", c.name, code, b.errOut.String())
		}
		if out := b.out.String() + b.errOut.String(); out != "nmbd: panic\n" || strings.Contains(out, "ghp_") {
			t.Errorf("%s: output %q", c.name, out)
		}
	}
}

// Finding 9: the panic text is scrubbed before it is cut. A token that lies across the cut is
// masked whole; cut first, its first bytes would no longer have a token's shape and would be
// written as they are.
func TestPanicTextScrubbedBeforeTheCut(t *testing.T) {
	const cut = 160 // the bound of the panic text as a number
	secret := tokenShape()
	for _, before := range []int{cut - 30, cut - 12, cut - 5, cut - 1} {
		l, out := testLogger(t, tclock.New(testStart(), nil), nil)
		l.panicLine(strings.Repeat("x", before-1) + " " + secret)
		text := out.String()
		line := lineOf(t, decodeLines(t, text), "panic")
		if strings.Contains(text, "ghp_") || strings.Contains(text, "a1B2") {
			t.Errorf("token at byte %d of the panic text: part of it is in the line: %s", before, text)
		}
		if got := line["err"].(string); len(got) > cut || !strings.HasPrefix(got, "xxxx") {
			t.Errorf("token at byte %d: err of %d bytes: %q", before, len(got), got)
		}
	}
}

// Finding 14: DEL and the C1 control characters are escaped like the other control characters
// in every string of a line (encoding/json passes them raw), also in one that did not go
// through the scrubber, such as the boot id; and what is escaped decodes to what was given.
func TestDeleteAndC1Escaped(t *testing.T) {
	var all []rune
	for r := rune(0); r <= 0xa1; r++ {
		all = append(all, r)
	}
	in := "a" + string(all) + "z\u2028\"\\"
	enc := appendString(nil, in)
	for _, r := range string(enc) {
		if r < 0x20 || r >= 0x7f && r <= 0x9f {
			t.Fatalf("raw control character %U in %q", r, enc)
		}
	}
	var back string
	if err := json.Unmarshal(enc, &back); err != nil || back != in {
		t.Fatalf("%q does not decode to the input: %q, %v", enc, back, err)
	}
	if got := string(appendString(nil, "\x7f\u009b")); got != `"\u007f\u009b"` {
		t.Fatalf("DEL and CSI encoded as %s", got)
	}
	l, out := testLogger(t, tclock.New(testStart(), nil), nil)
	l.emit(record{level: "in\x7ffo", event: "sandbox_state", msg: "a\x7fb\u009b[2Jc", values: []kv{{"state", "x\x7f\u0085y"}}, err: "e\x7f"})
	for _, r := range out.String() {
		if r == 0x7f || r >= 0x80 && r <= 0x9f {
			t.Fatalf("raw control character %U in %q", r, out.String())
		}
	}
}

// renamePanic panics at the n-th rename of a start (a kill between the two marker writes
// leaves the folder as this does), or fails the rename onto one name.
type renamePanic struct {
	*recOps
	renames, panicAt int
	failTo           string
}

func (r *renamePanic) Renameat(dirfd int, from, to string) error {
	r.renames++
	if r.renames == r.panicAt {
		panic("killed between the marker writes")
	}
	if to == r.failTo {
		return os.ErrPermission
	}
	return r.recOps.Renameat(dirfd, from, to)
}

// startValues are the values of every component_start line so far.
func (b *bed) startValues() []map[string]any {
	b.t.Helper()
	var got []map[string]any
	for _, l := range b.lines() {
		if l["event"] == "component_start" {
			got = append(got, values(b.t, l))
		}
	}
	return got
}

// B-R11, finding 14: a start that dies between its two marker writes is counted, and counted
// as not cleanly stopped, although the run marker it left in place is the clean one of the
// run before it.
func TestStartKilledBetweenTheMarkerWrites(t *testing.T) {
	b := newBed(t)
	b.runOnce() // start 1, stopped cleanly
	ops := &renamePanic{recOps: newRecOps(), panicAt: 2}
	b.ops = ops
	b.clk.Advance(time.Second)                                 // every start has its own started_ts, as on the wall clock
	if code := b.wait(b.launch(b.deps())); code != ExitPanic { // start 2 dies after its first marker write
		t.Fatalf("the cut start: exit %d", code)
	}
	if ops.renames != 2 {
		t.Fatalf("%d renames in the cut start: it was not cut between the two marker writes", ops.renames)
	}
	b.ops = nil
	b.clk.Advance(time.Second)
	b.runOnce() // start 3
	b.clk.Advance(time.Second)
	b.runOnce() // start 4, after a clean stop
	want := []map[string]any{
		{"reason": "unknown", "starts": float64(1), "unclean": float64(0)},
		{"reason": "unknown", "starts": float64(3), "unclean": float64(1)},
		{"reason": "clean", "starts": float64(4), "unclean": float64(1)},
	}
	if got := b.startValues(); !reflect.DeepEqual(got, want) {
		t.Fatalf("component_start lines (the cut start wrote none):\n got %v\nwant %v", got, want)
	}
}

// B-R11, finding 14: a clean run marker does not survive a start that could not write its own:
// that start is killed, and the next one must not read "clean".
func TestCleanMarkerDoesNotSurviveAFailedRunWrite(t *testing.T) {
	b := newBed(t)
	b.runOnce() // start 1, stopped cleanly: run.json says clean
	b.ops = &renamePanic{recOps: newRecOps(), failTo: runName}
	b.clk.Advance(time.Second)
	done := b.start() // start 2 cannot write run.json
	if _, err := os.Lstat(filepath.Join(b.dir, runName)); !os.IsNotExist(err) {
		t.Fatalf("the clean run.json of the run before is still there after a start that could not replace it: %v", err)
	}
	// Start 2 is killed: its folder lock goes with it, and nothing more is written.
	b.abandon(done)
	b.ops = nil
	b.clk.Advance(time.Second)
	b.runOnce() // start 3
	got := b.startValues()
	want := map[string]any{"reason": "unknown", "starts": float64(3), "unclean": float64(1)}
	if len(got) != 3 || !reflect.DeepEqual(got[2], want) {
		t.Fatalf("the start after the killed one: %v, want %v", got, want)
	}
}

// abandon ends a running daemon as a kill does, as far as the folder goes: its stop cannot
// write (every rename fails), then it is stopped.
func (b *bed) abandon(done <-chan int) {
	b.t.Helper()
	ops, ok := b.ops.(*renamePanic)
	if !ok {
		b.t.Fatal("abandon needs the renamePanic ops")
	}
	ops.recOps.leaveTemp(true)
	b.stopc <- os.Interrupt
	b.wait(done)
	b.stopc = make(chan os.Signal, stopBuffer)
}

// killRoot is the run root the killed children share: beside the private folders of each child
// (which lie two levels below the folder the parent gave them as TMPDIR).
func killRoot() string { return filepath.Join(os.TempDir(), "..", "..", "killroot") }

// tee writes the daemon's lines to the child's stdout (for the parent) and into a buffer (for
// the child, which waits for its start lines).
type tee struct {
	buf *syncBuf
	out io.Writer
}

func (w tee) Write(p []byte) (int, error) {
	_, _ = w.buf.Write(p)
	return w.out.Write(p)
}

// killedDaemon runs in a child: the daemon on the shared run root, with the machine's clock and
// no boot source (as the shipped RT-1043b1 binary) or with the fake clock (a known boot), until
// the parent kills it at the point "running".
func killedDaemon(knownBoot bool) func(testing.TB) {
	return func(tb testing.TB) {
		t, ok := tb.(*testing.T)
		if !ok {
			tb.Fatal("not a *testing.T")
			return
		}
		b := &bed{t: t, clk: tclock.New(testStart(), nil), root: killRoot(), uid: ownUID(), out: &syncBuf{}, errOut: &syncBuf{},
			stopc: make(chan os.Signal, stopBuffer), scrub: sharedScrubber()}
		d := b.deps()
		d.Stdout, d.Pid = tee{b.out, os.Stdout}, os.Getpid()
		if !knownBoot {
			d.Clock = clock.New(nil, nil)
		}
		done := b.launch(d)
		b.waitCount(lastStartLine, 1)
		host.Point("running")
		t.Fatalf("the daemon was not killed (exit %d)", b.wait(done))
	}
}

// B-R11, finding 3: three starts in a row, each ended by SIGKILL (a crash loop). Without a boot
// id (the shipped RT-1043b1 binary) no start claims a count: the lines carry the reason only
// and starts.json its format only; "starts 1, unclean 0" on every start was wrong. With a known
// boot the same three starts count 1, 2, 3 with 0, 1, 2 unclean runs.
func TestThreeKilledStarts(t *testing.T) {
	cases := []killCase{
		{"no boot id", "killed-unknown", false,
			[]map[string]any{{"reason": "unknown"}, {"reason": "unknown"}, {"reason": "unknown"}}, `{"format":"nmb-starts/1"}`},
		{"known boot", "killed-known", true, []map[string]any{
			{"reason": "unknown", "starts": float64(1), "unclean": float64(0)},
			{"reason": "unknown", "starts": float64(2), "unclean": float64(1)},
			{"reason": "unknown", "starts": float64(3), "unclean": float64(2)}}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { threeKilledStarts(t, c) })
	}
}

// killCase is one row of TestThreeKilledStarts.
type killCase struct {
	name, role string
	knownBoot  bool
	want       []map[string]any
	wantFile   string
}

func threeKilledStarts(t *testing.T, c killCase) {
	dir := t.TempDir()
	if !host.InChild() {
		mkdirMode(t, filepath.Join(dir, "killroot"), 0o755)
		mkdirMode(t, filepath.Join(dir, "killroot", "nmbd"), 0o750)
	}
	var got []map[string]any
	for start := 1; start <= 3; start++ {
		res := host.ReExec(t, c.role, killedDaemon(c.knownBoot), host.KillAt("running"), host.WithTmp(dir))
		if !res.Killed {
			t.Fatalf("start %d was not killed: exit %d, %v\n%s\n%s", start, res.ExitCode, res.Err, res.Stdout, res.Stderr)
		}
		got = append(got, startLines(t, string(res.Stdout))...)
	}
	if !reflect.DeepEqual(got, c.want) {
		t.Fatalf("component_start of the three killed starts:\n got %v\nwant %v", got, c.want)
	}
	file := strings.TrimSpace(string(readFile(t, filepath.Join(dir, "killroot", "nmbd", startsName))))
	var counts map[string]any
	if err := json.Unmarshal([]byte(file), &counts); err != nil {
		t.Fatalf("starts.json %q: %v", file, err)
	}
	if c.wantFile != "" && file != c.wantFile {
		t.Fatalf("starts.json %q, want %q", file, c.wantFile)
	}
	if c.wantFile == "" && (counts["starts"] != float64(3) || counts["unclean"] != float64(2)) {
		t.Fatalf("starts.json %v", counts)
	}
}

// startLines returns the values of the component_start lines in a child's output.
func startLines(t *testing.T, stdout string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, raw := range strings.Split(stdout, "\n") {
		if !strings.Contains(raw, `"event":"component_start"`) {
			continue
		}
		out = append(out, values(t, decodeLines(t, raw+"\n")[0]))
	}
	return out
}

// B-R07 with finding 1: a panic while stdout takes nothing. The panic line is waited for for
// flushBound and no longer; as it could not be written, the fixed line goes to stderr, and the
// exit code is 70.
func TestPanicWhileStdoutTakesNothing(t *testing.T) {
	b := newBed(t)
	g := newGate()
	defer close(g.open)
	d := b.deps()
	d.Stdout = g
	d.Clock = panicClock{Clock: b.clk, value: "ticker broke, token=" + tokenShape()}
	done := b.launch(d)
	if err := b.clk.BlockUntilPending(1, waitLimit); err != nil { // the timer of the last line
		t.Fatal(err)
	}
	b.clk.Advance(flushBound)
	if code := b.wait(done); code != 70 || b.errOut.String() != "nmbd: panic\n" {
		t.Fatalf("exit %d, stderr %q; want 70 and the fixed line", code, b.errOut.String())
	}
}
