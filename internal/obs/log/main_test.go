package log

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/statefile"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

func me() uint32 { return uint32(os.Getuid()) } // #nosec G115 -- a uid fits uint32

// testStart is the fake wall clock's start: a made-up moment.
var testStart = time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)

// fakeScrubber stands in for C-04's scrubber (T-C03-15 runs against it until C-04 exists): it
// marks every seeded secret and refuses the names of C-04's list that the tests use. It is the
// only implementation of Scrubber outside C-04, in a test file (loglint allows that).
type fakeScrubber struct {
	mu      sync.Mutex
	needles []string
}

func (f *fakeScrubber) seed(s ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.needles = append(f.needles, s...)
}

func (f *fakeScrubber) Scrub(dst, src []byte) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := string(src)
	for _, n := range f.needles {
		out = strings.ReplaceAll(out, n, "[REDACTED_SECRET]")
	}
	return append(dst, out...)
}

func (f *fakeScrubber) RefusedName(name string) bool {
	switch name {
	case "password", "psk", "token", "pppoe_user", "chat_id", "portal_password", "card", "wifi_password":
		return true
	}
	return false
}

// syncBuffer is a captured standard output.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// events records what the log writes into C-07's store.
type events struct {
	mu   sync.Mutex
	list []string
}

func (e *events) AddEvent(kind string, params ...Field) {
	ps := &parts{}
	vp := valuesPrep{scrub: &textScrub{s: &fakeScrubber{}}}
	ps.members = vp.members(params, false)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, kind+" "+string(appendObject(nil, ps.members)))
}

func (e *events) all() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.list...)
}

// bed is one process's log on a fake clock with a captured stream.
type bed struct {
	t      *testing.T
	clk    *fake.FakeClock
	core   *Core
	out    *syncBuffer
	scrub  *fakeScrubber
	events *events
	ctx    context.Context
}

func newBed(t *testing.T, change ...func(*Options)) *bed {
	t.Helper()
	b := &bed{t: t, clk: fake.New(testStart, nil), out: &syncBuffer{}, scrub: &fakeScrubber{},
		events: &events{}, ctx: tier.RealDeadline(t, 60*time.Second)}
	o := Options{Clock: b.clk, PID: 4242, Scrubber: b.scrub, Synced: func() bool { return true },
		Events: b.events, Stdout: b.out, Settings: DefaultSettings()}
	for _, ch := range change {
		ch(&o)
	}
	c, err := NewCore(o)
	if err != nil {
		t.Fatal(err)
	}
	b.core = c
	t.Cleanup(c.Close)
	return b
}

func (b *bed) logger(comp Component, o ComponentOptions) *Logger {
	b.t.Helper()
	l, err := b.core.Register(comp, o)
	if err != nil {
		b.t.Fatal(err)
	}
	return l
}

// lines returns the ring's lines of an event, decoded.
func (b *bed) lines(event string) []map[string]any {
	b.t.Helper()
	var out []map[string]any
	for _, raw := range allRecords(b.core) {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			b.t.Fatalf("a ring line is no JSON: %v: %s", err, raw)
		}
		if event == "" || m["event"] == event {
			out = append(out, m)
		}
	}
	return out
}

// allRecords pages through the whole ring from its oldest line.
func allRecords(c *Core) []json.RawMessage {
	var out []json.RawMessage
	cur := Cursor{Boot: c.cursorBoot(), PID: c.pid}
	for {
		p := c.Tail(Filter{Limit: TailLimitMax, After: &cur})
		out = append(out, p.Records...)
		cur = p.Cursor
		if !p.More {
			return out
		}
	}
}

// waitFor polls cond until it holds, bounded by the test's real deadline; timers of the fake
// clock run their functions on their own goroutines.
func (b *bed) waitFor(what string, cond func() bool) {
	b.t.Helper()
	for !cond() {
		select {
		case <-b.ctx.Done():
			b.t.Fatalf("waiting for %s: %v", what, b.ctx.Err())
		default:
			runtime.Gosched()
		}
	}
}

// folders are a component's RUN, LOG and PERSIST/log folders of a throwaway layout.
type folders struct {
	paths                *host.Paths
	run, logDir, persist Folder
	runPath, logPath     string
	persistPath          string
}

func compFolders(t testing.TB, comp string) folders {
	t.Helper()
	p := host.Layout(t)
	var f folders
	f.paths = p
	f.runPath, f.run = openComp(t, p, host.RootRun, "RUN", comp, false)
	f.logPath, f.logDir = openComp(t, p, host.RootLog, "LOG", comp, false)
	f.persistPath, f.persist = openComp(t, p, host.RootPersist, "PERSIST", filepath.Join("log", comp), true)
	return f
}

func openComp(t testing.TB, p *host.Paths, root, label, rel string, persistent bool) (string, Folder) {
	t.Helper()
	base, err := p.Dir(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, rel)
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatal(err)
	}
	r, err := statefile.OpenRoot(label, base, statefile.DirRule{UID: me(), GID: statefile.AnyGroup})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	d := r
	for _, part := range strings.Split(rel, "/") {
		d, err = d.Sub(part, statefile.DirRule{UID: me(), GID: statefile.AnyGroup, Mode: 0o750, Persistent: persistent})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.Close() })
	}
	return path, DirFolder(d)
}

// ramFS is a log RAM disk of the given size.
func ramFS(size uint64) func() LogFS {
	return func() LogFS { return LogFS{Size: FsSize{TotalBytes: size, Known: true}, RAM: true, RAMKnown: true} }
}

func (f folders) options(writers int, fs func() LogFS) ComponentOptions {
	return ComponentOptions{Run: f.run, Log: f.logDir, Persist: f.persist, LogFS: fs, Writers: writers,
		TailKeepers: 1, UID: me(), GID: statefile.AnyGroup}
}

// readAll returns every file below dir, concatenated (the test's own inspection of its
// throwaway folders).
func readAll(t *testing.T, dir string) []byte {
	t.Helper()
	var out []byte
	fsys := os.DirFS(dir)
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, path)
		out = append(out, b...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mustJSON(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

func tierCtx(t *testing.T) context.Context { return tier.RealDeadline(t, 60*time.Second) }

func newBenchClock() *fake.FakeClock { return fake.New(testStart, nil) }
