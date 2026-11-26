package routerd

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"

	"nmb/internal/redact"
	"nmb/internal/testbed/host"
)

// fakeRedirect stands for RedirectStderr in a test process, whose own descriptor 2 must stay:
// it keeps a copy of the crash file's descriptor (what dup3 would have put on 2) and hands the
// daemon its own stderr buffer.
type fakeRedirect struct {
	t      *testing.T
	mu     sync.Mutex
	fds    []int
	stderr *syncBuf
	err    error
	// onCall runs at the redirect, before anything else (an order check).
	onCall func()
}

func newFakeRedirect(t *testing.T) *fakeRedirect {
	f := &fakeRedirect{t: t, stderr: &syncBuf{}}
	t.Cleanup(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, fd := range f.fds {
			_ = syscall.Close(fd)
		}
	})
	return f
}

func (f *fakeRedirect) redirect(fd int) (io.Writer, error) {
	if f.onCall != nil {
		f.onCall()
	}
	if f.err != nil {
		return nil, f.err
	}
	kept, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_DUPFD_CLOEXEC, keepFDFrom)
	if errno != 0 {
		return nil, errno
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fds = append(f.fds, int(kept))
	return f.stderr, nil
}

// crashText writes text where the runtime's crash text would go: the last crash file put on
// "descriptor 2".
func (f *fakeRedirect) crashText(text string) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.fds) == 0 {
		f.t.Fatal("no crash file was put on descriptor 2")
	}
	if _, err := syscall.Write(f.fds[len(f.fds)-1], []byte(text)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeRedirect) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.fds)
}

// plantedTrace is a crash text of the runtime's shape whose first line holds a secret.
func plantedTrace() string {
	return "panic: planted, token=" + tokenShape() + "\n\ngoroutine 7 [running]:\nnmb/internal/routerd.x()\n\t/x.go:1 +0x4\n"
}

// runWith is one whole run with the fake redirector.
func (b *bed) runWith(f *fakeRedirect) int {
	b.t.Helper()
	d := b.deps()
	d.Redirect = f.redirect
	before, _ := b.out.count(lastStartLine)
	done := b.launch(d)
	if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
		b.t.Fatalf("the daemon did not reach its loop: %v", err)
	}
	b.waitCount(lastStartLine, before+1)
	return b.stop(done, syscall.SIGTERM)
}

// crashLines are the crash_trace lines written so far.
func (b *bed) crashLines() []map[string]any {
	var out []map[string]any
	for _, l := range b.lines() {
		if l["event"] == eventCrashTrace {
			out = append(out, l)
		}
	}
	return out
}

// B4-R4, B4-R5: a run puts crash.txt on descriptor 2 before it counts its start; a trace written
// there is, at the next start, one crash_trace line (bytes, the first line scrubbed and within
// 160 bytes), a copy in lastcrash.txt and an empty crash.txt. Starts without a crash before
// them write no such line.
func TestCrashTraceOneLine(t *testing.T) {
	b := newBed(t)
	f := newFakeRedirect(t)
	f.onCall = func() {
		if _, err := os.Lstat(filepath.Join(b.dir, startsName)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("starts.json was written before descriptor 2 was moved: %v", err)
		}
	}
	if code := b.runWith(f); code != ExitOK || len(b.crashLines()) != 0 {
		t.Fatalf("first run: exit %d, crash lines %v", code, b.crashLines())
	}
	f.onCall = nil
	trace := plantedTrace()
	f.crashText(trace)
	b.out.reset()
	if code := b.runWith(f); code != ExitOK {
		t.Fatalf("second run: exit %d", code)
	}
	b.checkCrashLine(trace)
	b.out.reset()
	if code := b.runWith(f); code != ExitOK || len(b.crashLines()) != 0 {
		t.Fatalf("third run (no crash before it): exit %d, crash lines %v", code, b.crashLines())
	}
	if got := string(readFile(t, filepath.Join(b.dir, lastCrashName))); got != trace {
		t.Errorf("lastcrash.txt changed by a run without a crash: %q", got)
	}
	if f.calls() != 3 {
		t.Errorf("%d redirects in three runs", f.calls())
	}
}

// checkCrashLine: one crash_trace line for trace, scrubbed and bounded; the trace kept in
// lastcrash.txt and crash.txt empty.
func (b *bed) checkCrashLine(trace string) {
	t := b.t
	t.Helper()
	lines := b.crashLines()
	if len(lines) != 1 {
		t.Fatalf("%d crash_trace lines, want 1: %s", len(lines), b.out.String())
	}
	first, _ := lines[0]["err"].(string)
	if got := values(t, lines[0])["bytes"]; got != float64(len(trace)) {
		t.Errorf("bytes %v, want %d", got, len(trace))
	}
	if msg, _ := lines[0]["msg"].(string); !strings.Contains(msg, "lastcrash.txt") || values(t, lines[0])["file"] != "lastcrash.txt" {
		t.Errorf("a copied trace named as %q, file %v", msg, values(t, lines[0])["file"])
	}
	// 160: the bound of the brief as a number, not the constant under test.
	if !strings.HasPrefix(first, "panic: planted, token=") || len(first) > 160 || strings.Contains(b.out.String(), "ghp_") ||
		strings.Contains(b.out.String(), "goroutine") {
		t.Errorf("first line %q; output %s", first, b.out.String())
	}
	if got := string(readFile(t, filepath.Join(b.dir, lastCrashName))); got != trace {
		t.Errorf("lastcrash.txt %q, want the trace", got)
	}
	if got := readFile(t, filepath.Join(b.dir, crashName)); len(got) != 0 {
		t.Errorf("crash.txt not emptied: %q", got)
	}
}

// B4-R5: a first line longer than the bound the scrubber reads is withheld, never cut raw.
func TestCrashTraceLongFirstLineWithheld(t *testing.T) {
	long := strings.Repeat("x", panicScanBytes+10) + tokenShape()[:6]
	if got := firstLine([]byte(long + "\nrest\n")); got != crashFirstWithheld {
		t.Errorf("first line of a long text: %q", got)
	}
	if got := firstLine([]byte("fatal error: x\r\nmore")); got != "fatal error: x" {
		t.Errorf("first line %q", got)
	}
	if got := firstLine([]byte("SIGABRT: abort")); got != "SIGABRT: abort" {
		t.Errorf("first line without a newline %q", got)
	}
}

// B4-R4 fails open: when descriptor 2 cannot be moved the daemon keeps writing its own lines to
// the stderr it was given, reports run_write_failed for the crash file, and runs on.
func TestCrashFileFailureKeepsStderr(t *testing.T) {
	b := newBed(t)
	f := newFakeRedirect(t)
	f.err = syscall.EPERM
	d := b.deps()
	d.Redirect = f.redirect
	d.Stdout = panicWriter{} // the writer goroutine panics: the fixed stderr line follows
	if code := b.wait(b.launch(d)); code != ExitPanic {
		t.Fatalf("exit %d", code)
	}
	if b.errOut.String() != "nmbd: panic\n" || f.stderr.String() != "" {
		t.Errorf("stderr given %q, redirected %q: the line must stay on the stderr given", b.errOut.String(), f.stderr.String())
	}
	b2 := newBed(t)
	f2 := newFakeRedirect(t)
	f2.err = syscall.EPERM
	if code := b2.runWith(f2); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	l := lineOf(t, b2.lines(), errRunWrite)
	if got := values(t, l)["file"]; got != "crash" {
		t.Errorf("run_write_failed for %v", got)
	}
}

// B4-R4: once descriptor 2 is moved, the daemon's own stderr lines go to the kept descriptor
// (the pipe procd reads), never into the crash file.
func TestOwnStderrLinesAfterTheRedirect(t *testing.T) {
	b := newBed(t)
	f := newFakeRedirect(t)
	d := b.deps()
	d.Redirect = f.redirect
	d.Stdout = panicWriter{}
	if code := b.wait(b.launch(d)); code != ExitPanic {
		t.Fatalf("exit %d", code)
	}
	if f.stderr.String() != "nmbd: panic\n" || b.errOut.String() != "" {
		t.Errorf("kept stderr %q, stderr given %q", f.stderr.String(), b.errOut.String())
	}
	if got := readFile(t, filepath.Join(b.dir, crashName)); len(got) != 0 {
		t.Errorf("the daemon's own line went into crash.txt: %q", got)
	}
}

// B4-R3 with item 2: a full folder (every write ENOSPC) with a trace to keep: the daemon starts,
// logs the one crash line, cannot keep the trace (run_write_failed lastcrash), leaves crash.txt
// and descriptor 2 as they were, and stops with 0.
func TestFullFolderKeepsTheTrace(t *testing.T) {
	b := newBed(t)
	trace := plantedTrace()
	writeFile(t, filepath.Join(b.dir, crashName), trace, 0o640)
	rec := newRecOps()
	rec.fail["write"] = syscall.ENOSPC
	b.ops = rec
	f := newFakeRedirect(t)
	if code := b.runWith(f); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	lines := b.crashLines()
	if len(lines) != 1 {
		t.Fatalf("%d crash lines", len(lines))
	}
	// Round 2, finding 2: the line says where the trace is, and it is not in lastcrash.txt.
	if msg, _ := lines[0]["msg"].(string); strings.Contains(msg, "lastcrash.txt") || !strings.Contains(msg, "crash.txt") ||
		values(t, lines[0])["file"] != "crash.txt" {
		t.Errorf("a trace that was not copied named as %q, file %v", msg, values(t, lines[0])["file"])
	}
	var files []any
	for _, l := range b.lines() {
		if l["event"] == errRunWrite {
			files = append(files, values(t, l)["file"])
		}
	}
	if len(files) == 0 || files[0] != "lastcrash" || f.calls() != 0 {
		t.Errorf("run_write_failed for %v, redirects %d", files, f.calls())
	}
	if got := string(readFile(t, filepath.Join(b.dir, crashName))); got != trace {
		t.Errorf("crash.txt %q, want the trace kept", got)
	}
}

// staleTempOps is a folder that is full while a stale temporary file of an earlier copy is in
// it: every write fails with ENOSPC until that file is gone (round 2, finding 3).
type staleTempOps struct {
	*recOps
	stale string
}

func (o staleTempOps) Write(fd int, p []byte) (int, error) {
	if _, err := os.Lstat(o.stale); err == nil {
		return 0, syscall.ENOSPC
	}
	return o.recOps.Write(fd, p)
}

// Round 2, finding 3: a crash during the copy of a trace leaves a 16 KiB temporary file. The
// next start sweeps it before it copies, so the copy finds the room it left.
func TestStaleCopySweptBeforeTheCopy(t *testing.T) {
	b := newBed(t)
	trace := plantedTrace()
	writeFile(t, filepath.Join(b.dir, crashName), trace, 0o640)
	stale := filepath.Join(b.dir, ".lastcrash.txt.999999.0123456789abcdef.tmp")
	writeFile(t, stale, strings.Repeat("x", crashMaxBytes), 0o600)
	b.ops = staleTempOps{recOps: newRecOps(), stale: stale}
	f := newFakeRedirect(t)
	if code := b.runWith(f); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if _, err := os.Lstat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the stale copy is still there: %v", err)
	}
	if got := string(readFile(t, filepath.Join(b.dir, lastCrashName))); got != trace {
		t.Errorf("lastcrash.txt %q, want the trace", got)
	}
	for _, l := range b.lines() {
		if l["event"] == errRunWrite {
			t.Errorf("a write failed: %v", l)
		}
	}
}

// Round 2, finding 5: after the redirect the lines of a start that ends early go to the kept
// stderr, not into crash.txt: the fixed panic line of a panic before there is a logger, and
// the refusal line of a scrubber that cannot be built.
func TestEarlyEndLinesGoToTheKeptStderr(t *testing.T) {
	cases := []struct {
		name  string
		build func() (*redact.Scrubber, error)
		want  string
		code  int
	}{
		{"panic", func() (*redact.Scrubber, error) { panic("scrubber broke, token=" + tokenShape()) }, "nmbd: panic\n", ExitPanic},
		{"refusal", func() (*redact.Scrubber, error) { return nil, errors.New("no") }, "nmbd: internal_error: scrubber not built\n", ExitFailure},
	}
	for _, c := range cases {
		b := newBed(t)
		f := newFakeRedirect(t)
		d := b.deps()
		d.Redirect = f.redirect
		d.Scrubber, d.buildScrubber = nil, c.build
		if code := b.wait(b.launch(d)); code != c.code {
			t.Errorf("%s: exit %d, want %d", c.name, code, c.code)
		}
		if f.stderr.String() != c.want || b.errOut.String() != "" {
			t.Errorf("%s: kept stderr %q, stderr given %q; want %q on the kept one", c.name, f.stderr.String(), b.errOut.String(), c.want)
		}
	}
}

// A crash file the daemon may not read (another owner's mode, a link) is one line with its
// reason; it is replaced by a fresh one of the daemon's own.
func TestCrashFileOfTheWrongShape(t *testing.T) {
	b := newBed(t)
	writeFile(t, filepath.Join(b.root, "victim"), "x\n", 0o640)
	if err := os.Symlink(filepath.Join(b.root, "victim"), filepath.Join(b.dir, crashName)); err != nil {
		t.Fatal(err)
	}
	f := newFakeRedirect(t)
	if code := b.runWith(f); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	lines := b.crashLines()
	if len(lines) != 1 || values(t, lines[0])["reason"] != "not_regular" {
		t.Fatalf("crash lines %v", lines)
	}
	info, err := os.Lstat(filepath.Join(b.dir, crashName))
	if err != nil || !info.Mode().IsRegular() || info.Size() != 0 || f.calls() != 1 {
		t.Fatalf("crash.txt %v, %v; redirects %d", info, err, f.calls())
	}
}

// crashNames are the names of the folder with the crash files (B4-R7).
var crashNames = regexp.MustCompile(`^(run\.json|starts\.json|ctl\.sock|crash\.txt|lastcrash\.txt)$`)

// B4-R7: many runs, every other one crashing with a trace of the kernel's bound, leave only
// the fixed names, the crash files within their bound and the rest within B-R10's 8 KiB.
func TestCrashesDoNotGrowTheFolder(t *testing.T) {
	b := newBed(t)
	f := newFakeRedirect(t)
	trace := plantedTrace() + strings.Repeat("\t/frame.go:1 +0x4\n", (crashMaxBytes-200)/18)
	for i := 0; i < 20; i++ {
		if code := b.runWith(f); code != ExitOK {
			t.Fatalf("run %d: exit %d", i, code)
		}
		if i%2 == 0 {
			f.crashText(trace)
		}
		b.out.reset()
	}
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	var other int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !crashNames.MatchString(e.Name()) {
			t.Fatalf("entry %q in the folder (%v)", e.Name(), err)
		}
		switch {
		case e.Name() == crashName || e.Name() == lastCrashName:
			if info.Size() > crashMaxBytes {
				t.Errorf("%s: %d bytes", e.Name(), info.Size())
			}
		case info.Mode().IsRegular():
			other += info.Size()
		}
	}
	if other > 8<<10 {
		t.Errorf("%d bytes besides the crash files", other)
	}
}

// B4-R4 with the real descriptors: a child process runs the daemon with RedirectStderr and then
// dies of an unrecovered panic in a goroutine of its own. Its stderr (the pipe procd would
// read) gets nothing of the runtime's text; crash.txt has all of it; the next start writes the
// one line. The child's run folder is below the TMPDIR this test gives it: a child that dies
// removes nothing.
func TestStderrMovedToCrashFile(t *testing.T) {
	tmp := t.TempDir()
	res := host.ReExec(t, "routerd-crash", crashChild, host.WithTmp(tmp))
	if host.InChild() {
		return
	}
	if res.Err != nil || res.ExitCode != 2 {
		t.Fatalf("child: exit %d, %v; stderr %q; stdout %q", res.ExitCode, res.Err, res.Stderr, res.Stdout)
	}
	if strings.Contains(string(res.Stderr), "goroutine") || strings.Contains(string(res.Stderr), "panic:") {
		t.Fatalf("the runtime's text reached the child's stderr: %q", res.Stderr)
	}
	b := newBedAt(t, childRoot(t, tmp))
	trace := string(readFile(t, filepath.Join(b.dir, crashName)))
	if !strings.HasPrefix(trace, "panic: planted crash") || !strings.Contains(trace, "goroutine ") {
		t.Fatalf("crash.txt %q", trace)
	}
	f := newFakeRedirect(t)
	if code := b.runWith(f); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	lines := b.crashLines()
	if len(lines) != 1 || !strings.HasPrefix(lines[0]["err"].(string), "panic: planted crash") ||
		strings.Contains(b.out.String(), "ghp_") {
		t.Fatalf("crash lines %v", lines)
	}
}

// childRoot finds the run root the child left below tmp: the folder that holds nmbd/crash.txt.
func childRoot(t *testing.T, tmp string) string {
	var found []string
	err := filepath.WalkDir(tmp, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == crashName && filepath.Base(filepath.Dir(path)) == "nmbd" {
			found = append(found, filepath.Dir(filepath.Dir(path)))
		}
		return nil
	})
	if err != nil || len(found) != 1 {
		t.Fatalf("crash files of the child below its TMPDIR: %v, %v", found, err)
	}
	return found[0]
}

// crashChild runs the daemon with the real redirect and then panics outside any wrapper.
func crashChild(tb testing.TB) {
	t, ok := tb.(*testing.T)
	if !ok {
		tb.Fatal("not a *testing.T")
		return
	}
	// Below the TMPDIR the parent gave (host.Layout may put RUN elsewhere): the parent finds it
	// there. The path may be too long for the control socket; the daemon then runs without it.
	root := filepath.Join(t.TempDir(), "r")
	mkdirMode(t, root, 0o755)
	mkdirMode(t, filepath.Join(root, "nmbd"), 0o750)
	b := newBedAt(t, root)
	d := b.deps()
	d.Redirect = RedirectStderr
	done := b.launch(d)
	if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
		t.Fatalf("the daemon did not reach its loop: %v", err)
	}
	b.waitCount(lastStartLine, 1)
	crashed := make(chan struct{})
	go func() {
		defer close(crashed)
		panic("planted crash, token=" + tokenShape())
	}()
	<-crashed
	<-done
}
