package log

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/statefile"
)

// fileNames lists a folder's names and sizes (the test's own inspection).
func fileNames(t *testing.T, dir string) map[string]int64 {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, e := range ents {
		if fi, err := e.Info(); err == nil {
			out[e.Name()] = fi.Size()
		}
	}
	return out
}

func firstSeq(t *testing.T, path string) int64 {
	t.Helper()
	raw, err := os.ReadFile(path) // #nosec G304 -- the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Seq int64 `json:"seq"`
	}
	if err := json.Unmarshal(raw[:bytes.IndexByte(raw, '\n')], &m); err != nil {
		t.Fatal(err)
	}
	return m.Seq
}

// T-C03-10 (T-LOG-5; REQ-CL-0245, REQ-TS-0093, REQ-CL-0246): the file rotates within its budget
// with the stable names .1 and .2, the oldest the highest number; never a third copy; budget
// facts in the status.
func TestFileRotation(t *testing.T) {
	f := compFolders(t, "netd")
	b := newBed(t, func(o *Options) {
		o.Settings.MaxBytes, o.Settings.BackupCount = 64<<10, 2
	})
	l := b.logger(CompNetd(), f.options(1, ramFS(48<<20)))
	text := strings.Repeat("r", 300)
	for i := range 1000 {
		l.Info("rotation", "a line", Int("i", int64(i)), Str("t", text))
	}
	b.core.Close()
	names := fileNames(t, f.logPath)
	if len(names) != 3 || names["netd.jsonl.1"] == 0 || names["netd.jsonl.2"] == 0 {
		t.Fatalf("files: %v", names)
	}
	for n, size := range names {
		if size > 64<<10 {
			t.Errorf("%s has %d bytes, more than max_bytes", n, size)
		}
	}
	s0 := firstSeq(t, filepath.Join(f.logPath, "netd.jsonl"))
	s1 := firstSeq(t, filepath.Join(f.logPath, "netd.jsonl.1"))
	s2 := firstSeq(t, filepath.Join(f.logPath, "netd.jsonl.2"))
	if !(s2 < s1 && s1 < s0) {
		t.Errorf("first seq: .2 %d, .1 %d, active %d: the oldest must be the highest number", s2, s1, s0)
	}
	if b.core.count.rotations.Load() == 0 {
		t.Error("no rotation counted")
	}
}

// failFolder is a folder whose appends fail with ENOSPC while full is set (the unit tier's
// stand-in for F-06's FailFS, which is not on this branch).
type failFolder struct {
	Folder
	full *bool
}

type failFile struct {
	AppendFile
	full *bool
}

func (f failFolder) OpenAppend(name string, r statefile.FileRule) (AppendFile, error) {
	a, err := f.Folder.OpenAppend(name, r)
	if err != nil {
		return nil, err
	}
	return failFile{AppendFile: a, full: f.full}, nil
}

func (f failFile) WriteLines(p []byte) error {
	if *f.full {
		return &os.PathError{Op: "write", Path: "netd.jsonl", Err: syscall.ENOSPC}
	}
	return f.AppendFile.WriteLines(p)
}

// sinksDrained tells whether both sinks have failed at least the component's regular lines and
// their queues are empty, so no line of this minute can fail after the clock moves.
func sinksDrained(b *bed, l *Logger, regular int64) bool {
	return b.core.count.failed[sinkFile].Load() >= regular && b.core.count.failed[sinkStream].Load() >= regular &&
		len(l.st.file.lines) == 0 && len(b.core.stream.ch) == 0
}

// closedOut is a standard output whose reader went away.
type closedOut struct{}

func (closedOut) Write([]byte) (int, error) { return 0, syscall.EPIPE }

// T-C03-11 (REQ-PP-0153, REQ-TS-0088, KF-0140, O-F04-298): with the log disk full and standard
// output closed at the same time the caller never blocks or fails; one sink_failed a minute per
// sink goes to the other sinks; the ring holds them; a failing sink_failed line is never
// reported again (no loop).
func TestFullDiskAndClosedStdout(t *testing.T) {
	full := true
	f := compFolders(t, "netd")
	b := newBed(t, func(o *Options) { o.Stdout = closedOut{} })
	opts := f.options(1, ramFS(48<<20))
	opts.Log = failFolder{Folder: f.logDir, full: &full}
	l := b.logger(CompNetd(), opts)
	for minute := range 3 {
		for i := range 200 {
			l.Info("busy", "a line", Int("i", int64(minute*1000+i)))
		}
		b.waitFor("the sink_failed lines", func() bool { return len(b.lines(eventSinkFailed)) >= 2*(minute+1) })
		// Every line of this minute, and the other sink's sink_failed line, has failed in both
		// sinks before the clock moves: a line still queued would fail in the next minute.
		b.waitFor("both sinks drained", func() bool { return sinksDrained(b, l, int64(200*(minute+1))) })
		b.clk.Advance(time.Minute)
	}
	got := b.lines(eventSinkFailed)
	bySink := map[string]int{}
	for _, m := range got {
		bySink[m["values"].(map[string]any)["sink"].(string)]++
		if m["comp"] != "log" || m["level"] != "warn" {
			t.Errorf("sink_failed line: %v", m)
		}
	}
	if bySink["file"] != 3 || bySink["stream"] != 3 || len(got) != 6 {
		t.Errorf("sink_failed lines per sink: %v (%d lines), want 3 each", bySink, len(got))
	}
	d := detailsOf(t, b.core)["sinks"].(map[string]any)
	if fs := d["file"].(map[string]any); fs["last_code"] != "no_space" || fs["failed"].(float64) < 600 {
		t.Errorf("file sink status: %v", fs)
	}
	if ss := d["stream"].(map[string]any); ss["last_code"] != "closed" {
		t.Errorf("stream sink status: %v", ss)
	}
	full = false
	l.Info("after", "the disk has room again")
	b.core.Close()
	if !strings.Contains(string(readAll(t, f.logPath)), `"event":"after"`) {
		t.Error("the file sink did not write again once the disk had room")
	}
}

// T-C03-12 (KF-0254, PF-06): a second writer of the same component's file is refused at start,
// with an error naming the folder, also after a rotation and after a log.purge (the lock is on the
// folder's descriptor, never on the file).
func TestSecondWriterRefused(t *testing.T) {
	f := compFolders(t, "netd")
	b := newBed(t, func(o *Options) { o.Settings.MaxBytes = 64 << 10 })
	l := b.logger(CompNetd(), f.options(1, ramFS(48<<20)))
	second := func(when string) {
		c, err := NewCore(Options{Clock: b.clk, PID: 7, Settings: DefaultSettings()})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, again := openComp(t, f.paths, "LOG", "LOG", "netd", false) // the folder opened afresh, as another process does
		_, err = c.Register(CompNetd(), ComponentOptions{Log: again, LogFS: ramFS(48 << 20), Writers: 1, UID: me(),
			GID: statefile.AnyGroup})
		if err == nil || !strings.Contains(err.Error(), "LOG/netd") {
			t.Errorf("%s: a second writer got %v", when, err)
		}
	}
	second("at start")
	for i := range 400 {
		l.Info("fill", strings.Repeat("f", 200), Int("i", int64(i)))
	}
	b.waitFor("a rotation", func() bool { return b.core.count.rotations.Load() > 0 })
	second("after a rotation")
	if _, err := l.Purge(ScopeAll); err != nil {
		t.Fatal(err)
	}
	second("after a purge")
}

// T-C03-18 (REQ-PP-0064, REQ-PP-0195, REQ-PP-0149, REQ-AR-0049): without LOG and PERSIST roots no
// file is opened anywhere; LOG on a persistent file system turns the file sink off with the
// status reason (Q4, provisional).
func TestSinksWithoutRoots(t *testing.T) {
	f := compFolders(t, "netd")
	b := newBed(t)
	l := b.logger(CompNetd(), ComponentOptions{Run: f.run, Writers: 1, TailKeepers: 1, UID: me(), GID: statefile.AnyGroup})
	l.Warn("no_roots", "a warning")
	p := b.logger(CompProbe(), ComponentOptions{Log: f.logDir, LogFS: func() LogFS {
		return LogFS{Size: FsSize{TotalBytes: 1 << 30, Known: true}, RAMKnown: true}
	}, Writers: 1, UID: me(), GID: statefile.AnyGroup})
	p.Warn("persistent", "a warning")
	b.core.Close()
	for _, dir := range []string{f.logPath, f.persistPath} {
		if names := fileNames(t, dir); len(names) != 0 {
			t.Errorf("%s holds %v", dir, names)
		}
	}
	comps := detailsOf(t, b.core)["components"].([]any)
	got := map[string]any{}
	for _, c := range comps {
		m := c.(map[string]any)
		got[m["comp"].(string)] = m["file"].(map[string]any)["off"]
	}
	if got["netd"] != OffNoRoot || got["probe"] != OffPersistentFS {
		t.Errorf("file off reasons: %v", got)
	}
	if lf := b.lines("log_file_off"); len(lf) != 1 || lf[0]["values"].(map[string]any)["reason"] != OffPersistentFS {
		t.Errorf("log_file_off lines: %v", lf)
	}
}
