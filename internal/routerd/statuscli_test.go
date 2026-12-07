package routerd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/sandbox"
	"nmb/internal/status"
)

// plainOK is the plain answer of a freshly started daemon of the bed (bed.deps: no clock-sync
// reader, no build information), byte for byte.
const plainOK = "daemon: ok\nage_ms: 0\nerrors: 0\nlast_restart: unknown\nprofile: router\npid: 4242\nuptime_s: 0\n" +
	"starts: 1\nunclean: 0\nsandbox: installed\nseccomp_default: errno\ngomaxprocs: 1\nmem_limit_bytes: 5242880\n" +
	"gc_percent: 50\nrss_kb: 4321\nvm_data_kb: 9876\ngo_sys_kb: 3456\ngo_heap_kb: 789\nlog_write_errors: 0\n"

// B-R24 (brief 3.5): the plain answer: one "key: value" line each, the keys in the fixed order
// (daemon, age_ms, errors, last_restart, then the details members), exit code 0 for a known
// record in the state ok; and the age is the reader's own boot time minus the record's.
func TestStatusPlainGolden(t *testing.T) {
	b := newBed(t)
	done := b.start()
	code, out, errOut := b.ask(false)
	if code != ExitOK || out != plainOK || errOut != "" {
		t.Fatalf("exit %d, stderr %q\n got %q\nwant %q", code, errOut, out, plainOK)
	}
	// 3.2 s later, without a tick of the daemon: the same record, older.
	b.clk.Suspend(3200 * time.Millisecond)
	if _, out, _ := b.ask(false); !strings.HasPrefix(out, "daemon: ok\nage_ms: 3200\n") {
		t.Fatalf("3.2 s later: %q", out)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// B-R24: the exit code is 0 only for a known record in the state ok. Every other state of a
// known record is printed as it is and gives 1 (brief 3.5), with its errors named.
func TestStatusExitCodeByState(t *testing.T) {
	b := newBed(t)
	state := "ok"
	b.serveFake(func() json.RawMessage {
		return b.goodRecord(func(rec map[string]any) {
			rec["state"] = state
			if state == "degraded" {
				rec["errors"] = []any{map[string]any{"code": "run_write_failed", "since_ts": 5}, map[string]any{"code": "status_listen_failed", "since_ts": 6}}
			}
		})
	})
	for _, c := range []struct {
		state    string
		wantCode int
	}{{"ok", 0}, {"starting", 1}, {"degraded", 1}, {"failed", 1}, {"stopping", 1}} {
		state = c.state
		code, out, errOut := b.ask(false)
		if code != c.wantCode || !strings.HasPrefix(out, "daemon: "+c.state+"\nage_ms: 0\n") || errOut != "" {
			t.Errorf("state %s: exit %d, stdout %q, stderr %q; want exit %d", c.state, code, out, errOut, c.wantCode)
		}
		wantErrors := "\nerrors: 0\nlast_restart: clean\n"
		if c.state == "degraded" {
			wantErrors = "\nerrors: 2 run_write_failed status_listen_failed\nlast_restart: clean\n"
		}
		if !strings.Contains(out, wantErrors) {
			t.Errorf("state %s: %q lacks %q", c.state, out, wantErrors)
		}
		codeJSON, outJSON, _ := b.ask(true)
		var a answer
		if err := json.Unmarshal([]byte(outJSON), &a); err != nil || codeJSON != c.wantCode || !a.Known || a.Record["state"] != c.state {
			t.Errorf("state %s as JSON: exit %d, %q, %v", c.state, codeJSON, outJSON, err)
		}
	}
}

// B-R23 (F-04c 3.10.4): a record that is not fresh is never printed as current. The client
// judges with its own boot stamp: older than max_age_ms is stale (exactly max_age_ms is still
// fresh), another boot id is other_boot, a stamp ahead of the reader's own clock is ahead, a
// record of another component or one that is no record is invalid; when the reader does not
// know its own boot nothing can be judged. In each case the answer is "unknown" with the
// reason and nothing of the record, in both forms, and the exit code is 1. Planted: the
// record printed without the judgement.
func TestStatusNeverShowsAStaleRecordAsCurrent(t *testing.T) {
	b := newBed(t)
	now, _ := b.clk.Boot()
	var raw json.RawMessage
	fake := b.serveFake(func() json.RawMessage { return raw })
	for _, c := range staleCases(now.Ms) {
		raw = b.goodRecord(c.change)
		code, out, errOut := b.ask(false)
		codeJSON, outJSON, _ := b.ask(true)
		if c.wantReason == "" {
			if code != ExitOK || codeJSON != ExitOK || !strings.HasPrefix(out, "daemon: ok\nage_ms: 15000\n") {
				t.Errorf("%s: exit %d, %q; want a known record", c.name, code, out)
			}
			continue
		}
		want := "daemon: unknown\nreason: " + c.wantReason + "\n"
		wantJSON := `{"known":false,"reason":"` + c.wantReason + `"}` + "\n"
		if code != ExitFailure || out != want || errOut != "" || codeJSON != ExitFailure || outJSON != wantJSON {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; JSON exit %d, %q\nwant %q and %q", c.name, code, out, errOut, codeJSON, outJSON, want, wantJSON)
		}
	}
	// The reader's own boot is unknown: a perfectly fresh record is still unknown.
	raw = b.goodRecord(nil)
	d := b.client(false)
	d.Clock = bootless{b.clk}
	if code, out, _ := b.askWith(d); code != ExitFailure || out != "daemon: unknown\nreason: boot_unknown\n" {
		t.Errorf("a reader without a boot stamp: exit %d, %q", code, out)
	}
	if fake.requests.Load() == 0 {
		t.Fatal("the stand-in daemon was never asked: the test proves nothing")
	}
}

// staleCase is a record that is not what a fresh record of the daemon is; wantReason "" is a
// record that is still fresh.
type staleCase struct {
	name       string
	change     func(rec map[string]any)
	wantReason string
}

// staleCases are the records of the freshness test, for a reader whose boot time is nowMs.
func staleCases(nowMs int64) []staleCase {
	return []staleCase{
		{"exactly max_age_ms old", func(rec map[string]any) { rec["as_of_mono"] = nowMs - 15000 }, ""},
		{"one ms older than max_age_ms", func(rec map[string]any) { rec["as_of_mono"] = nowMs - 15001 }, "stale"},
		{"an hour old", func(rec map[string]any) { rec["as_of_mono"] = nowMs - 3600000 }, "stale"},
		{"of another boot", func(rec map[string]any) { rec["boot"] = bootOf(2) }, "other_boot"},
		{"one ms ahead of the reader", func(rec map[string]any) { rec["as_of_mono"] = nowMs + 1 }, "ahead"},
		{"of another component", func(rec map[string]any) { rec["component"] = "web" }, "invalid"},
		{"of another format", func(rec map[string]any) { rec["format"] = "nmb-status/2" }, "invalid"},
		{"without its boot", func(rec map[string]any) { delete(rec, "boot") }, "invalid"},
		{"with a member more", func(rec map[string]any) { rec["host"] = "router" }, "invalid"},
		{"with a state that is none", func(rec map[string]any) { rec["state"] = "fine" }, "invalid"},
		{"with a null member", func(rec map[string]any) { rec["errors"] = nil }, "invalid"},
		{"an empty object", func(rec map[string]any) { clear(rec) }, "invalid"},
	}
}

// B-R23 (KF-0267; brief 3.5): the client reaches the socket only through checked handles and
// only when the daemon's user owns it. Nothing is there, the folder is not what it must be,
// the name is no socket, the socket is nobody's: each is "unknown, no_answer" with a code on
// stderr and exit code 1, and nothing is created, changed or sent.
func TestStatusClientRefusals(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(b *bed)
		wantErr string
	}{
		{"no daemon: the folder is empty", func(*bed) {}, "nmbd: status_unreachable: unavailable\n"},
		{"no run folder", func(b *bed) { removeAll(b.t, b.dir) }, "nmbd: run_dir_refused: RUN/nmbd missing\n"},
		{"no run root", func(b *bed) { removeAll(b.t, b.root) }, "nmbd: run_dir_refused: RUN missing\n"},
		{"the folder is writable by others", func(b *bed) { chmod(b.t, b.dir, 0o757) }, "nmbd: run_dir_refused: RUN/nmbd bad_folder\n"},
		{"the folder has another mode", func(b *bed) { chmod(b.t, b.dir, 0o700) }, "nmbd: run_dir_refused: RUN/nmbd bad_folder\n"},
		{"the root is writable by others", func(b *bed) { chmod(b.t, b.root, 0o777) }, "nmbd: run_dir_refused: RUN bad_folder\n"},
		{"the folder is a link", func(b *bed) {
			elsewhere := filepath.Join(b.root, "elsewhere")
			mkdirMode(b.t, elsewhere, 0o750)
			removeAll(b.t, b.dir)
			symlink(b.t, elsewhere, b.dir)
		}, "nmbd: run_dir_refused: RUN/nmbd bad_folder\n"},
		{"the socket's name is a file", func(b *bed) { writeFile(b.t, filepath.Join(b.dir, "ctl.sock"), "x", 0o660) },
			"nmbd: status_unreachable: refused peer_mismatch\n"},
		{"the socket's name is a folder", func(b *bed) { mkdirMode(b.t, filepath.Join(b.dir, "ctl.sock"), 0o750) },
			"nmbd: status_unreachable: refused peer_mismatch\n"},
		{"the socket's name is a link to a socket", func(b *bed) {
			real := filepath.Join(b.root, "real.sock")
			listenAt(b.t, real)
			symlink(b.t, real, filepath.Join(b.dir, "ctl.sock"))
		}, "nmbd: status_unreachable: refused peer_mismatch\n"},
		{"a socket nobody listens on", func(b *bed) { closedSocketAt(b.t, filepath.Join(b.dir, "ctl.sock")) },
			"nmbd: status_unreachable: unavailable\n"},
	}
	for _, c := range cases {
		b := newBed(t)
		c.setup(b)
		before := b.treeIfAny()
		for _, asJSON := range []bool{false, true} {
			want := "daemon: unknown\nreason: no_answer\n"
			if asJSON {
				want = `{"known":false,"reason":"no_answer"}` + "\n"
			}
			code, out, errOut := b.ask(asJSON)
			if code != ExitFailure || out != want || errOut != c.wantErr {
				t.Errorf("%s (json %v): exit %d, stdout %q, stderr %q; want %q and %q", c.name, asJSON, code, out, errOut, want, c.wantErr)
			}
		}
		if after := b.treeIfAny(); strings.Join(after, "\n") != strings.Join(before, "\n") {
			t.Errorf("%s: the client changed the folder:\n%v\n%v", c.name, before, after)
		}
	}
}

// treeIfAny is tree, or nothing when the run root itself is not there.
func (b *bed) treeIfAny() []string {
	b.t.Helper()
	if !exists(b.root) {
		return nil
	}
	return b.tree()
}

// B-R23 (KF-0267), the unit stand-in for an impostor (the test has one user; the namespace
// tier has two): the socket and its server are checked against the user the client expects.
// A client that expects another user than the one who owns and serves the socket refuses it
// with peer_mismatch and sends nothing: the stand-in daemon sees no request.
func TestStatusClientChecksTheSocketsUser(t *testing.T) {
	b := newBed(t)
	fake := b.serveFake(func() json.RawMessage { return b.goodRecord(nil) })
	dir, err := b.folder().handles()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	if view, why := askSocket(b.clk, dir, b.uid); !view.Known || why != "" {
		t.Fatalf("the socket's own user expected: %+v, %q", view, why)
	}
	asked := fake.requests.Load()
	for _, other := range []uint32{b.uid + 1, 0x7fffffff} {
		if other == b.uid {
			continue
		}
		view, why := askSocket(b.clk, dir, other)
		if view.Known || view.Reason != status.ReasonNoAnswer || why != "status_unreachable: refused peer_mismatch" {
			t.Errorf("uid %d expected: %+v, %q; want no_answer and peer_mismatch", other, view, why)
		}
	}
	if fake.requests.Load() != asked {
		t.Fatal("a request reached a socket of an unexpected user")
	}
}

// B-R23: the client takes no lock and leaves the daemon alone: asked 50 times while the
// daemon runs, each answer is the daemon's, the folder is as it was, and the daemon stops
// cleanly afterwards.
func TestStatusClientIsReadOnly(t *testing.T) {
	b := newBed(t)
	done := b.start()
	before := b.tree()
	for i := 0; i < 50; i++ {
		if code, out, errOut := b.ask(i%2 == 1); code != ExitOK || errOut != "" {
			t.Fatalf("ask %d: exit %d, %q, stderr %q", i, code, out, errOut)
		}
	}
	if after := b.tree(); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("the client changed the folder:\n%v\n%v", before, after)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// failAfter is an output that takes n bytes and then fails.
type failAfter struct{ room int }

func (w *failAfter) Write(p []byte) (int, error) {
	if len(p) > w.room {
		n := w.room
		w.room = 0
		return n, errors.New("closed")
	}
	w.room -= len(p)
	return len(p), nil
}

// B-R24: an answer that cannot be written is exit code 1 (brief 3.5: "output error"), with a
// code on stderr, also when the record itself is fine; and a client without an output is
// refused before anything is opened.
func TestStatusOutputError(t *testing.T) {
	b := newBed(t)
	done := b.start()
	for _, room := range []int{0, 10} {
		d := b.client(false)
		errOut := &syncBuf{}
		d.Out, d.Stderr = &failAfter{room: room}, errOut
		if code := statusBody(d); code != ExitFailure || errOut.String() != "nmbd: output_failed\n" {
			t.Errorf("an output with room for %d bytes: exit %d, stderr %q", room, code, errOut.String())
		}
	}
	d := b.client(false)
	errOut := &syncBuf{}
	d.Stderr = errOut
	if code := statusBody(d); code != ExitFailure || errOut.String() != "nmbd: internal_error: missing dependency\n" {
		t.Errorf("no output: exit %d, stderr %q", code, errOut.String())
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// A panic in the client is the fixed line and exit code 70, with nothing of the panic value.
func TestStatusClientPanic(t *testing.T) {
	b := newBed(t)
	d := b.client(false)
	d.Folder.Ops = panicOps{newRecOps()}
	code, out, errOut := b.askWith(d)
	if code != ExitPanic || out != "" || errOut != "nmbd: panic\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// B-R25 (brief 3.5; A3 5.2): Status with the proof another package can write down does not
// enter the client: exit code 1, the one refusal line, nothing on stdout, and no call on the
// run folder although a daemon is there to be asked. Planted: Status without its check.
func TestStatusRefusesTheZeroProof(t *testing.T) {
	var declared sandbox.Proof
	proofs := map[string]sandbox.Proof{"literal": {}, "declared": declared, "new": *new(sandbox.Proof)}
	if p, err := sandbox.Require(sandbox.Outcome{}); err != nil {
		proofs["of a refused Require"] = p
	} else {
		t.Fatal("sandbox.Require gives a proof for the zero Outcome")
	}
	b := newBed(t)
	done := b.start()
	for name, proof := range proofs {
		for _, asJSON := range []bool{false, true} {
			ops := newRecOps()
			d := b.client(asJSON)
			d.Folder.Ops = ops
			var out strings.Builder
			errOut := &syncBuf{}
			d.Out, d.Stderr = &out, errOut
			if code := Status(proof, d); code != ExitFailure || out.String() != "" || errOut.String() != zeroProofLine {
				t.Errorf("%s (json %v): exit %d, stdout %q, stderr %q", name, asJSON, code, out.String(), errOut.String())
			}
			if len(ops.roots) != 0 || len(ops.names) != 0 {
				t.Errorf("%s: the client touched the run folder: opened %v, named %v", name, ops.roots, ops.names)
			}
		}
	}
	if code := Status(sandbox.Proof{}, StatusDeps{}); code != ExitFailure {
		t.Fatalf("no dependencies: exit %d", code)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// The client makes its own clock from the boot source when it is given none, and builds its
// own scrubber when it is given none (as cmd/nmbd runs it): with fixture files that say what
// the daemon's clock says, the record is known and its age is the difference of the two.
func TestStatusClientOnItsOwnClockAndScrubber(t *testing.T) {
	b := newBed(t)
	done := b.start()
	stamp, _ := b.clk.Boot()
	// The daemon's stamp is 11231.000 s; the client's uptime file says 2.5 s more.
	src := fixtureFiles(t, bootOfFull(1)+"\n", "11233.50 1.00\n")
	if got, _ := clock.New(src, nil).Boot(); got.Boot != stamp.Boot {
		t.Fatalf("the fixture's boot %q is not the bed's %q", got.Boot, stamp.Boot)
	}
	d := StatusDeps{Boot: src, Folder: b.folder()}
	code, out, errOut := b.askWith(d)
	if code != ExitOK || !strings.HasPrefix(out, "daemon: ok\nage_ms: 2500\n") || errOut != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	other := fixtureFiles(t, bootOfFull(2)+"\n", "11233.50 1.00\n")
	if code, out, _ := b.askWith(StatusDeps{Boot: other, Folder: b.folder()}); code != ExitFailure || out != "daemon: unknown\nreason: other_boot\n" {
		t.Fatalf("a reader of another boot: exit %d, %q", code, out)
	}
	if code, out, _ := b.askWith(StatusDeps{Folder: b.folder()}); code != ExitFailure || out != "daemon: unknown\nreason: boot_unknown\n" {
		t.Fatalf("a reader without a boot source: exit %d, %q", code, out)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// RTFIX1: below MinAvail, or with MemAvailable unreadable, the client asks nothing: one line with
// the code memory_low, no answer, exit 1; at MinAvail it asks as before.
func TestStatusClientNeedsMemory(t *testing.T) {
	b := newBed(t)
	done := b.start()
	asked := 0
	avail := func(n int64, err error) func() (int64, error) {
		return func() (int64, error) { asked++; return n, err }
	}
	for _, a := range []func() (int64, error){avail(3<<20-1, nil), avail(0, errors.New("no meminfo"))} {
		code, out, errOut := b.askWith(StatusDeps{Folder: b.folder(), Avail: a, MinAvail: 3 << 20})
		if code != ExitFailure || out != "" || !strings.Contains(errOut, "memory_low") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
	}
	code, out, _ := b.askWith(StatusDeps{Folder: b.folder(), Avail: avail(3<<20, nil), MinAvail: 3 << 20})
	if code != ExitFailure || out != "daemon: unknown\nreason: boot_unknown\n" || asked != 3 {
		t.Fatalf("at the floor: exit %d, %q, %d reads", code, out, asked)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

func symlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

// listenAt makes a listening Unix socket at a path of the test's own folder.
func listenAt(t *testing.T, path string) {
	t.Helper()
	fd := socketAt(t, path)
	if err := syscall.Listen(fd, 1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
}

// closedSocketAt leaves a socket's name behind that nobody listens on.
func closedSocketAt(t *testing.T, path string) {
	t.Helper()
	_ = syscall.Close(socketAt(t, path))
}

func socketAt(t *testing.T, path string) int {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The path of the test bed's folder can be longer than a socket address takes: bind by
	// the name, from inside the folder's parent.
	dir, name := filepath.Split(path)
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	err = syscall.Bind(fd, &syscall.SockaddrUnix{Name: name})
	t.Chdir(old)
	if err != nil {
		t.Fatal(err)
	}
	return fd
}

// bootOfFull is the whole boot id of the fake clock's n-th reserved boot.
func bootOfFull(n uint32) string { return reservedBootID(n) }
