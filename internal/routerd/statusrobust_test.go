package routerd

import (
	"bytes"
	"context"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/redact"
	"nmb/internal/statefile"
	tclock "nmb/internal/testbed/clock"
)

// bindOps fails the bind of the control socket while failing is set, and counts the tries and
// the calls that would change a socket by its name.
type bindOps struct {
	*recOps
	mu                    sync.Mutex
	failing               bool
	binds, chmods, chowns int
}

func (o *bindOps) Bind(fd int, name string) error {
	o.mu.Lock()
	o.binds++
	failing := o.failing
	o.mu.Unlock()
	if failing {
		return syscall.EACCES
	}
	return o.recOps.Bind(fd, name)
}

func (o *bindOps) Chmod(name string, mode uint32) error {
	o.mu.Lock()
	o.chmods++
	o.mu.Unlock()
	return o.recOps.Chmod(name, mode)
}

func (o *bindOps) Lchown(name string, uid, gid int) error {
	o.mu.Lock()
	o.chowns++
	o.mu.Unlock()
	return o.recOps.Lchown(name, uid, gid)
}

func (o *bindOps) tries() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.binds
}

func (o *bindOps) fail(on bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.failing = on
}

// ticks moves the bed's clock by n tick periods.
func (b *bed) ticks(n int) {
	for i := 0; i < n; i++ {
		b.clk.Advance(TickPeriod)
	}
}

// wantTries fails the test unless the socket was tried exactly want times.
func wantTries(t *testing.T, ops *bindOps, want int, when string) {
	t.Helper()
	if got := ops.tries(); got != want {
		t.Fatalf("%s: %d tries to make the socket, want %d", when, got, want)
	}
}

// B-R12 (brief 3.7): a control socket that cannot be made does not stop the daemon. It starts,
// writes one status_listen_failed line and stays up; it tries again once every 60 s on the
// monotonic clock, not before and not in a loop; when a try works it writes status_listen_ok
// and serves, and the error is gone from its record. Planted: a retry on every tick; no retry.
func TestSocketRetriedEvery60s(t *testing.T) {
	b := newBed(t)
	ops := &bindOps{recOps: newRecOps(), failing: true}
	b.ops = ops
	done := b.start()
	if got := events(b.lines()); !reflect.DeepEqual(got, []string{"component_start", "sandbox_state", "status_listen_failed"}) {
		t.Fatalf("the start: events %v", got)
	}
	wantTries(t, ops, 1, "at the start")
	if code, out, errOut := b.ask(false); code != ExitFailure || out != "daemon: unknown\nreason: no_answer\n" || errOut != "nmbd: status_unreachable: unavailable\n" {
		t.Fatalf("without a socket: exit %d, %q, %q", code, out, errOut)
	}
	// 55 s: eleven ticks and no new try. The wall clock jumps meanwhile; it changes nothing.
	b.clk.StepWall(-48 * time.Hour)
	b.ticks(11)
	b.sig <- syscall.SIGHUP // a line made after the ticks: the loop is still at 55 s
	b.waitCount(`"event":"signal_ignored"`, 1)
	wantTries(t, ops, 1, "within 55 s")
	b.ticks(1) // 60 s
	b.waitCount(`"event":"status_listen_failed"`, 2)
	wantTries(t, ops, 2, "after 60 s")
	ops.fail(false)
	b.ticks(12) // 120 s
	b.waitCount(`"event":"status_listen_ok"`, 1)
	wantTries(t, ops, 3, "after 120 s")
	// The line is written before the record is published in the same tick: ask until it is.
	b.eventually("the record is ok and without errors once the socket is made", func() bool {
		a := b.record()
		errs, _ := a.Record["errors"].([]any)
		return a.Known && a.Record["state"] == "ok" && len(errs) == 0
	})
	b.ticks(24) // no further try once it listens
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	wantTries(t, ops, 3, "at the stop")
	if n := strings.Count(b.out.String(), `"event":"status_listen_failed"`); n != 2 {
		t.Fatalf("%d status_listen_failed lines, want one per try that failed", n)
	}
}

// B-R12 (brief 3.7): a marker that cannot be written makes the state degraded with the error
// run_write_failed, since the time of the failure, for the rest of the run; the client prints
// it and exits 1.
func TestWriteFailureIsDegraded(t *testing.T) {
	b := newBed(t)
	rec := newRecOps()
	rec.fail["fsync"] = syscall.EIO
	b.ops = rec
	done := b.start()
	code, out, errOut := b.ask(false)
	if code != ExitFailure || !strings.HasPrefix(out, "daemon: degraded\nage_ms: 0\nerrors: 1 run_write_failed\nlast_restart: unknown\n") || errOut != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	a := b.record()
	errs, _ := a.Record["errors"].([]any)
	if len(errs) != 1 || !reflect.DeepEqual(errs[0], map[string]any{"code": "run_write_failed", "since_ts": float64(testStart().UnixMilli())}) {
		t.Fatalf("errors %v", errs)
	}
	if a = b.tick(); a.Record["state"] != "degraded" {
		t.Fatalf("after a tick: %v", a.Record)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// B-R15 (brief 5.4): the control socket gets its mode 0660 without any change of a file by its
// path: the folder's own Chmod and Lchown are never called (the filter refuses fchmodat and
// lchown), whatever the umask of the process is, and that umask is the same afterwards (the
// mask is changed on the socket's own thread only). Planted: the socket's Ops not wrapped
// (statefile then calls chmod by name).
func TestSocketModeWithoutChmodByPath(t *testing.T) {
	for _, mask := range []int{0, 0o022, 0o077, 0o777} {
		b := newBed(t)
		ops := &bindOps{recOps: newRecOps()}
		b.ops = ops
		old := syscall.Umask(mask)
		done := b.start()
		after := syscall.Umask(old)
		if after != mask {
			t.Errorf("umask %04o: the process's umask is %04o after the socket was made", mask, after)
		}
		var st syscall.Stat_t
		if err := syscall.Lstat(filepath.Join(b.dir, "ctl.sock"), &st); err != nil {
			t.Fatal(err)
		}
		// 0660: the mode of F-04c 3.10.1 as a number.
		if st.Mode&syscall.S_IFMT != syscall.S_IFSOCK || st.Mode&0o7777 != 0o660 {
			t.Errorf("umask %04o: ctl.sock has mode %o", mask, st.Mode)
		}
		if ops.chmods != 0 || ops.chowns != 0 || ops.tries() != 1 {
			t.Errorf("umask %04o: %d chmod and %d chown calls by name, %d binds; want 0, 0, 1", mask, ops.chmods, ops.chowns, ops.tries())
		}
		if code, out, _ := b.ask(false); code != ExitOK {
			t.Errorf("umask %04o: the socket does not answer: %q", mask, out)
		}
		b.stop(done, syscall.SIGTERM)
	}
}

// The wrapped Ops fail closed: a mode other than the socket's is refused, a change of owner by
// name is refused, and neither reaches the folder's own calls.
func TestSocketOpsRefuseOtherChanges(t *testing.T) {
	inner := &bindOps{recOps: newRecOps()}
	ops := withSocketMode(inner)
	if err := ops.Chmod("x", 0o660); err != nil {
		t.Errorf("the socket's own mode: %v", err)
	}
	for _, mode := range []uint32{0o600, 0o666, 0o640, 0o4660, 0} {
		if err := ops.Chmod("x", mode); err != syscall.EPERM {
			t.Errorf("mode %o: %v, want EPERM", mode, err)
		}
	}
	if err := ops.Lchown("x", 0, 0); err != syscall.EPERM {
		t.Errorf("lchown: %v, want EPERM", err)
	}
	if inner.chmods != 0 || inner.chowns != 0 {
		t.Fatalf("%d chmod and %d chown calls reached the folder's calls", inner.chmods, inner.chowns)
	}
	if ipc.SocketMode != 0o660 {
		t.Fatalf("the socket's mode is %o", ipc.SocketMode)
	}
	var _ statefile.Ops = ops
}

// The wrapped Bind by itself, on a thread that shares its file-system state with the process
// (the test's own, unlike statefile's folder thread): the socket is made with mode 0660
// whatever the mask was, and the mask is what it was afterwards. Planted: the mask not put back.
func TestSocketOpsBindSetsAndRestoresTheMask(t *testing.T) {
	b := newBed(t)
	t.Chdir(b.dir)
	for i, mask := range []int{0o022, 0, 0o777} {
		name := "probe" + itoa(i) + ".sock"
		fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		old := syscall.Umask(mask)
		err = withSocketMode(statefile.SystemOps()).Bind(fd, name)
		after := syscall.Umask(old)
		_ = syscall.Close(fd)
		var st syscall.Stat_t
		if err != nil || syscall.Lstat(name, &st) != nil {
			t.Fatalf("umask %04o: bind: %v", mask, err)
		}
		if after != mask || st.Mode&0o7777 != 0o660 {
			t.Errorf("umask %04o: the socket has mode %o, the mask is %04o afterwards", mask, st.Mode&0o7777, after)
		}
		removeAll(t, name)
	}
}

// dialRaw connects to the bed's control socket as a plain client (by the socket's name, from
// inside its folder: the bed's path is longer than a socket address takes).
func (b *bed) dialRaw() *net.UnixConn {
	b.t.Helper()
	b.t.Chdir(b.dir)
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: "ctl.sock", Net: "unix"})
	if err != nil {
		b.t.Fatalf("dial: %v", err)
	}
	b.t.Cleanup(func() { _ = c.Close() })
	return c
}

// floodFrames is how many frames the flooding client sends.
const floodFrames = 500

// hostileClients opens every kind of client that holds a server up: connections that say
// nothing, one that sends half a frame and stops, one that sends requests for ever and never
// reads an answer (until the socket's buffers are full both ways), and a flood of frames the
// server refuses. It returns when every frame of the flood is answered.
func (b *bed) hostileClients() {
	b.t.Helper()
	for i := 0; i < 3; i++ {
		b.dialRaw() // silent
	}
	half := b.dialRaw()
	if _, err := half.Write([]byte(`{"v":1,"id":1,"verb":"status.get","args":{`)); err != nil {
		b.t.Fatal(err)
	}
	deaf := b.dialRaw()
	go func() { // ends when the server closes the connection
		frame := []byte(`{"v":1,"id":1,"verb":"status.get","args":{}}` + "\n")
		for {
			if _, err := deaf.Write(frame); err != nil {
				return
			}
		}
	}()
	flood := b.dialRaw()
	var frames bytes.Buffer
	for i := 0; i < floodFrames; i++ {
		frames.WriteString(`{"v":1,"id":` + itoa(i+1) + `,"verb":"no.such_verb","args":{}}` + "\n")
	}
	var answered atomic.Int64
	go func() { // the answers are counted and thrown away
		buf := make([]byte, 4096)
		for {
			n, err := flood.Read(buf)
			answered.Add(int64(bytes.Count(buf[:n], []byte{'\n'})))
			if err != nil {
				return
			}
		}
	}()
	if _, err := flood.Write(frames.Bytes()); err != nil {
		b.t.Fatal(err)
	}
	b.eventually("every frame of the flood is answered", func() bool { return answered.Load() >= floodFrames })
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for ; n > 0; n /= 10 {
		d = append([]byte{byte('0' + n%10)}, d...)
	}
	return string(d)
}

// The task's rule for the status path: a client that stalls or floods can neither block the
// daemon's loop nor its stop. With silent connections, half a frame, a client that never reads
// its answers and 500 refused frames, the loop still handles its signals and ticks, a real
// client is still answered, the flood is one ipc_refused line per tick (counted, not one line
// per frame), and the stop returns at once with exit code 0 and the clean marker, without the
// clock moving (a stop that waited for a client would never return here).
func TestHostileClientsCannotBlockTheLoopOrTheStop(t *testing.T) {
	b := newBed(t)
	done := b.start()
	b.hostileClients()
	b.sig <- syscall.SIGHUP
	b.waitCount(`"event":"signal_ignored"`, 1)
	if code, out, errOut := b.ask(false); code != ExitOK {
		t.Fatalf("a real client beside the hostile ones: exit %d, %q, %q", code, out, errOut)
	}
	b.clk.Advance(TickPeriod)
	b.waitCount(`"event":"ipc_refused"`, 1)
	refused := values(t, lineOf(t, b.lines(), "ipc_refused"))
	if refused["count"] != float64(floodFrames) || refused["code"] != "unknown_verb" || refused["uid"] != float64(b.uid) || refused["verb"] != nil {
		t.Fatalf("the ipc_refused line: %v", refused)
	}
	if strings.Contains(b.out.String(), "no.such_verb") {
		t.Fatal("the peer's own text is in the log")
	}
	code := b.stop(done, syscall.SIGTERM)
	lines := b.lines()
	stop := values(t, lineOf(t, lines, "component_stop"))
	if code != ExitOK || stop["status_close_timeout"] != nil {
		t.Fatalf("exit %d, stop line %v", code, stop)
	}
	if run := b.readMarker(runName); run["stop"] != "clean" {
		t.Fatalf("run.json %v", run)
	}
	if n := len(lines); n > 12 {
		t.Fatalf("%d log lines for %d refused frames: %v", n, floodFrames, events(lines))
	}
}

// The same on the machine's own clock, in real time (B-R05: the stop within 2 s): the daemon
// with the hostile clients connected and its stdout a pipe nobody reads stops within the
// brief's bound, measured, with the clean marker written.
func TestStopWithHostileClientsInRealTime(t *testing.T) {
	r := startReal(t, stalledPipe(t))
	for !exists(filepath.Join(r.b.dir, "ctl.sock")) {
		r.pause(2 * time.Millisecond)
	}
	r.b.hostileClients()
	r.pause(50 * time.Millisecond)
	took := r.stopWithin(syscall.SIGTERM)
	t.Logf("stop with hostile clients and stdout stalled: %v", took)
}

// A panic in the status server's handler does not reach the runtime's printer, past the
// scrubber: it is answered as an internal error without the panic's text, and the loop is told
// once, however many handlers panic. The daemon's loop then ends the daemon with the fixed
// panic line on stderr and exit code 70 (F-04c 3.7.2), as it does when the writer of the
// lines is gone.
func TestServerPanicEndsTheDaemonWithTheFixedLine(t *testing.T) {
	st := &statusPath{broken: make(chan struct{})}
	h := st.guarded(func(context.Context, *ipc.Request) (any, error) { panic("handler broke, token=" + tokenShape()) })
	for i := 0; i < 2; i++ {
		res, err := h(context.Background(), &ipc.Request{})
		if res != nil || ipc.CodeOf(err) != ipc.CodeInternal || strings.Contains(err.Error(), "ghp_") {
			t.Fatalf("the answer of a handler that panicked: %v, %v", res, err)
		}
	}
	select {
	case <-st.broken:
	default:
		t.Fatal("the loop was not told")
	}
	b := newBed(t)
	dir, err := b.folder().open(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	dm := b.deps().daemon(dir)
	dm.count()
	dm.log = newLogger(b.out, b.clk, b.scrub, testPid, nil)
	done := make(chan int, 1)
	go func() { done <- dm.run() }()
	b.waitCount(lastStartLine, 1)
	dm.status.fail()
	if code := b.wait(done); code != ExitPanic || b.errOut.String() != "nmbd: panic\n" {
		t.Fatalf("exit %d, stderr %q; want 70 and the fixed line", code, b.errOut.String())
	}
	dm.abandonServer()
}

// Brief 3.6, section 8 (the EndRecord rule of internal/redact): every line is a record of its
// own. A key block that begins in one line and never ends cannot swallow the line after it:
// the scrubber is asked once per text and keeps nothing between the calls, which is what
// redact.Writer's EndRecord does for a stream. Shown both ways: the second line is written
// whole, and each text scrubbed by itself equals the same text written to a redact.Writer
// and ended with EndRecord.
func TestEveryLineIsItsOwnRecord(t *testing.T) {
	scrub := sharedScrubber()
	// The block's first line is put together here, so that this file holds no key block of
	// its own; the body is filler of the alphabet a key is written in.
	const label, body = "OPENSSH PRIVATE KEY", "QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo"
	open := "-----BEGIN " + label + "-----\n" + strings.Repeat(body, 2)
	after := "the line after it, with a number 4242"
	l, out := testLogger(t, tclock.New(testStart(), nil), scrub)
	l.emit(record{level: levelWarn, event: "run_write_failed", msg: open, values: []kv{{"detail", open}}, err: open})
	l.emit(record{level: levelInfo, event: "signal_ignored", msg: after, values: []kv{{"detail", after}}, err: after})
	lines := decodeLines(t, out.String())
	if len(lines) != 2 {
		t.Fatalf("%d lines: %s", len(lines), out.String())
	}
	if strings.Contains(out.String(), body) {
		t.Fatalf("the key block is in the output: %s", out.String())
	}
	second := lines[1]
	if second["msg"] != after || second["err"] != after || values(t, second)["detail"] != after {
		t.Fatalf("the line after an unended block: %v", second)
	}
	for _, text := range []string{open, after, "token=" + tokenShape(), "plain"} {
		line := text + "\n"
		var stream bytes.Buffer
		w := redact.NewWriter(&stream, scrub)
		for i := 0; i < 2; i++ { // twice: the second record starts clean
			if _, err := w.Write([]byte(line)); err != nil {
				t.Fatal(err)
			}
			if err := w.EndRecord(); err != nil {
				t.Fatal(err)
			}
		}
		once := string(scrub.Scrub(nil, []byte(line)))
		if stream.String() != once+once {
			t.Errorf("%q: the Writer with EndRecord gives %q, one call per line %q twice", text, stream.String(), once)
		}
	}
}

// The notices of the server are counted by kind and written as one line per kind (notices.go).
func TestNoticesAreCountedByKind(t *testing.T) {
	var log noticeLog
	if got := noticeRecords(log.drain()); len(got) != 0 {
		t.Fatalf("no notice, %d lines", len(got))
	}
	for i := 0; i < 500; i++ {
		log.add(ipc.Notice{Event: "ipc_refused", UID: 7, Verb: "status.get", Code: ipc.CodeRefused})
	}
	log.add(ipc.Notice{Event: "ipc_refused", UID: 9, Code: ipc.CodeUnknownVerb})
	log.add(ipc.Notice{Event: "ipc_peer_unknown", UID: 9})
	log.add(ipc.Notice{Event: "something new \x1b[2J", UID: 1})
	got := noticeRecords(log.drain())
	want := []record{
		{level: levelWarn, event: "ipc_refused", msg: "status socket notice", values: []kv{{"count", int64(501)}, {"uid", int64(9)}, {"code", "unknown_verb"}}},
		{level: levelWarn, event: "ipc_peer_unknown", msg: "status socket notice", values: []kv{{"count", int64(1)}, {"uid", int64(9)}}},
		{level: levelWarn, event: "ipc_other", msg: "status socket notice", values: []kv{{"count", int64(1)}, {"uid", int64(1)}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lines\n got %v\nwant %v", got, want)
	}
	if again := noticeRecords(log.drain()); len(again) != 0 {
		t.Fatalf("drained twice: %v", again)
	}
	for _, kind := range noticeKinds {
		if !validEvent(kind) {
			t.Errorf("%q is no event code", kind)
		}
	}
}
