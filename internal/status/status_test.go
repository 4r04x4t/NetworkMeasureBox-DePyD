package status

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/statefile"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

func me() uint32 { return uint32(os.Getuid()) } // #nosec G115 -- a uid fits uint32

const maxAge = 10 * time.Second

func newClock() *fake.FakeClock { return fake.New(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC), nil) }

func info() (string, int64, bool) { return "info", 0, false }

func publisher(t *testing.T, clk *fake.FakeClock, restartTS int64) *Publisher {
	t.Helper()
	p, err := NewPublisher(Options{Clock: clk, Component: "netd", MaxAge: maxAge, Version: "dev+0123456789ab",
		LastRestart: Restart{Reason: "first_start", TS: restartTS}, Level: info})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// read is what a reader in the same process sees: the record decoded and judged with its clock.
func read(t *testing.T, p *Publisher, clk *fake.FakeClock) View {
	t.Helper()
	b, err := p.Record()
	if err != nil {
		t.Fatal(err)
	}
	rec, err := Decode(b)
	if err != nil {
		t.Fatalf("Decode of the publisher's own record: %v (%s)", err, b)
	}
	now, ok := clk.Boot()
	return Judge(rec, now, ok)
}

// T-C03-82 (with T-IPC-3; O-F04-355, O-F04-362): Touch keeps an idle component fresh; a hung loop
// (no Touch) goes unknown after max_age_ms; another boot id is unknown; a restart within the
// boot is a new instance with seq 1, fresh; an unknown boot on either side is unknown.
func TestFreshness(t *testing.T) {
	clk := newClock()
	p := publisher(t, clk, 1000)
	if err := p.Publish(Update{State: StateOK, Errors: nil}); err != nil {
		t.Fatal(err)
	}
	if v := read(t, p, clk); !v.Known || v.Record.Seq != 2 || v.Record.State != StateOK {
		t.Fatalf("fresh in the same boot: %+v", v)
	}
	for i := 0; i < 10; i++ {
		clk.Advance(maxAge / 2)
		p.Touch()
	}
	if v := read(t, p, clk); !v.Known || v.Record.Seq != 2 {
		t.Fatalf("an idle component that touches: %+v", v)
	}
	clk.Advance(maxAge + time.Millisecond)
	if v := read(t, p, clk); v.Known || v.Reason != ReasonStale {
		t.Fatalf("a hung loop after max_age_ms: %+v", v)
	}
	p.Touch()
	otherBootAndRestart(t, clk, p)
}

// otherBootAndRestart: after a reboot the old record is unknown; a new process in the new boot
// is a new instance with seq 1, fresh; an unknown boot of the reader and a record ahead of the
// reader's clock are unknown.
func otherBootAndRestart(t *testing.T, clk *fake.FakeClock, p *Publisher) {
	t.Helper()
	old, _ := p.Record()
	clk.NewBoot(time.Minute)
	oldRec, _ := Decode(old)
	if now, ok := clk.Boot(); Judge(oldRec, now, ok).Reason != ReasonOtherBoot {
		t.Fatal("a record of the boot before was not unknown")
	}
	restarted := publisher(t, clk, 2000)
	v := read(t, restarted, clk)
	if !v.Known || v.Record.Seq != 1 || v.Record.Instance() == oldRec.Instance() {
		t.Fatalf("a restart within the boot: %+v", v)
	}
	if Judge(v.Record, clockStamp(clk), false).Reason != ReasonBootUnknown {
		t.Fatal("a reader without its boot judged a record")
	}
	ahead := v.Record
	ahead.AsOfMono += int64(time.Hour / time.Millisecond)
	if Judge(ahead, clockStamp(clk), true).Reason != ReasonAhead {
		t.Fatal("a record ahead of the reader's clock was judged fresh")
	}
}

func clockStamp(clk *fake.FakeClock) nmbclock.BootStamp {
	b, _ := clk.Boot()
	return b
}

// A publisher whose clock does not know the boot has no record: a placeholder boot or
// as_of_mono would be a value that pretends to be one (F-04c 3.1 point 3; review round 1).
// status.get answers unavailable with the reason boot_unknown, and the reader shows unknown with
// that reason; status.watch is refused the same way.
func TestUnknownBootIsUnknown(t *testing.T) {
	clk := fake.New(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC), nil, fake.WithBootUnknown())
	p := publisher(t, clk, 1)
	if b, err := p.Record(); !errors.Is(err, ErrBootUnknown) || b != nil {
		t.Fatalf("a record without its boot stamp: %s, %v", b, err)
	}
	if err := p.Publish(Update{State: StateOK}); err != nil {
		t.Fatalf("Publish while the boot is unknown: %v", err)
	}
	sb := serve(t, clk, p)
	ctx := tier.RealDeadline(t, 30*time.Second)
	if v := Get(ctx, clk, sb.dial(t), "netd"); v.Known || v.Reason != ReasonBootUnknown {
		t.Fatalf("status.get: %+v", v)
	}
	_, err := sb.dial(t).Stream(ctx, VerbWatch, struct{}{}, nil)
	if e, ok := err.(*ipc.Error); !ok || e.Code != ipc.CodeUnavailable || e.Reason() != string(ReasonBootUnknown) {
		t.Fatalf("status.watch: %v", err)
	}
}

// The library refuses to publish without max_age_ms of at least 5 s, a component code, a level
// source, or a version text; and refuses updates that are not of the record's grammar, or whose
// details a reader would refuse (an integer outside ±(2^53 − 1), nesting past the record's 32
// levels; review round 1).
func TestPublisherRefuses(t *testing.T) {
	clk := newClock()
	good := Options{Clock: clk, Component: "netd", MaxAge: maxAge, LastRestart: Restart{Reason: "clean", TS: 1}, Level: info}
	bad := map[string]func(*Options){
		"max_age below 5 s": func(o *Options) { o.MaxAge = 4 * time.Second },
		"no max_age":        func(o *Options) { o.MaxAge = 0 },
		"not a code":        func(o *Options) { o.Component = "Net-D" },
		"no level":          func(o *Options) { o.Level = nil },
		"no clock":          func(o *Options) { o.Clock = nil },
		"version":           func(o *Options) { o.Version = "1.0 beta" },
		"restart":           func(o *Options) { o.LastRestart.Reason = "" },
	}
	for what, change := range bad {
		o := good
		change(&o)
		if _, err := NewPublisher(o); err == nil {
			t.Errorf("a publisher with %s was made", what)
		}
	}
	p, err := NewPublisher(good)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []Update{{State: "up"}, {State: StateOK, Errors: []ErrorItem{{Code: "Bad Code"}}},
		{State: StateOK, Details: []Member{{Name: "a", Value: 1}, {Name: "a", Value: 2}}},
		{State: StateOK, Details: []Member{{Name: "a", Value: func() {}}}},
		{State: StateOK, Errors: make([]ErrorItem, MaxErrors+1)},
		{State: StateOK, Details: []Member{{Name: "big", Value: uint64(1) << 60}}},
		{State: StateOK, Details: []Member{{Name: "deep", Value: nested(31)}}}} {
		if err := p.Publish(u); err == nil {
			t.Errorf("update %+v accepted", u)
		}
	}
}

// nested is a value n arrays deep.
func nested(n int) any {
	v := any(1)
	for i := 0; i < n; i++ {
		v = []any{v}
	}
	return v
}

// T-C03-81 (O-F04-353): a record whose details pass 63 KiB is cut by the values rule (long texts
// first, then members from the last back), with details_cut, and served whole inside one IPC
// frame by status.get; status.watch sends each new record.
func TestRecordCutAndServed(t *testing.T) {
	clk := newClock()
	p := publisher(t, clk, 1)
	big := strings.Repeat("x", 40<<10)
	list := make([]int, 12000) // 24,000 bytes: not a text, so dropped whole
	if err := p.Publish(Update{State: StateDegraded, Errors: []ErrorItem{{Code: "link_down", SinceTS: 5}},
		Details: []Member{{Name: "first", Value: "kept"}, {Name: "second", Value: big},
			{Name: "third", Value: list}, {Name: "fourth", Value: list}, {Name: "fifth", Value: list}}}); err != nil {
		t.Fatal(err)
	}
	b, _ := p.Record()
	var d map[string]any
	rec, err := Decode(b)
	if err != nil || len(b) > 64512 || !rec.DetailsCut || json.Unmarshal(rec.Details, &d) != nil ||
		d["first"] != "kept" || d["third"] == nil || d["fourth"] == nil || d["fifth"] != nil {
		t.Fatalf("cut record (%d bytes): %v, cut %v, details %d members", len(b), err, rec.DetailsCut, len(d))
	}
	second, _ := d["second"].(string)
	wantCut(t, second, big)
	sb := serve(t, clk, p)
	ctx := tier.RealDeadline(t, 30*time.Second)
	v := Get(ctx, clk, sb.dial(t), "netd")
	if !v.Known || v.Record.State != StateDegraded || !v.Record.DetailsCut {
		t.Fatalf("status.get: %+v", v)
	}
	watchSeesPublish(t, ctx, sb, p)
}

// O-F04-355 for a watcher (review round 2, contract minor 2): a Touch reaches the subscribers
// (status.watch) as a record with the same seq and a later as_of, so a watcher's reader rule
// keeps a healthy idle component fresh; a component that stops touching sends nothing more.
func TestTouchReachesWatchers(t *testing.T) {
	clk := newClock()
	p := publisher(t, clk, 1)
	sub := p.Subscribe(2)
	defer sub.Close()
	clk.Advance(time.Second)
	p.Touch()
	select {
	case b := <-sub.C():
		rec, err := Decode(b)
		if err != nil || rec.Seq != 1 || rec.AsOfMono != clockStamp(clk).Ms {
			t.Fatalf("the touched record: %+v, %v", rec, err)
		}
	default:
		t.Fatal("a Touch sent no record to the watchers")
	}
}

func watchSeesPublish(t *testing.T, ctx context.Context, sb served, p *Publisher) {
	t.Helper()
	wc := sb.dial(t)
	var first json.RawMessage
	ev, err := wc.Stream(ctx, VerbWatch, struct{}{}, &first)
	if err != nil {
		t.Fatalf("status.watch: %v", err)
	}
	if err := p.Publish(Update{State: StateOK}); err != nil {
		t.Fatal(err)
	}
	var next json.RawMessage
	if err := ev.Next(ctx, &next); err != nil {
		t.Fatal(err)
	}
	if rec, err := Decode(next); err != nil || rec.State != StateOK || rec.Seq != 3 {
		t.Fatalf("watched record %+v, %v", rec, err)
	}
}

// served is a publisher's verbs on RUN/netd/ctl.sock of a throwaway layout.
type served struct {
	clk *fake.FakeClock
	dir *statefile.Dir
}

func serve(t *testing.T, clk *fake.FakeClock, p *Publisher) served {
	t.Helper()
	dir := runDir(t)
	srv, err := ipc.NewServer(ipc.Config{Clock: clk, Self: []string{"netd"}, Peers: everyone{},
		Verbs: []ipc.Verb{p.GetVerb(getSpec()), p.WatchVerb(watchSpec())}})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(dir, ipc.SocketName, statefile.AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return served{clk: clk, dir: dir}
}

func (sb served) dial(t *testing.T) *ipc.Client {
	t.Helper()
	cl, err := ipc.Dial(context.Background(), sb.clk, ipc.ComponentTarget(sb.dir, me()),
		[]ipc.Spec{getSpec(), watchSpec()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

func getSpec() ipc.Spec { return ipc.Spec{Name: VerbGet, Callers: ipc.Callers{AnyComponent: true}} }
func watchSpec() ipc.Spec {
	return ipc.Spec{Name: VerbWatch, Callers: ipc.Callers{AnyComponent: true}, Stream: true}
}

type everyone struct{}

func (everyone) ComponentOf(uint32) ([]string, error) { return []string{"web"}, nil }

func runDir(t *testing.T) *statefile.Dir {
	t.Helper()
	run, err := host.Layout(t).Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(run, "netd"), 0o750); err != nil {
		t.Fatal(err)
	}
	owner := me()
	root, err := statefile.OpenRoot("RUN", run, statefile.DirRule{UID: owner, GID: statefile.AnyGroup})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	d, err := root.Sub("netd", statefile.DirRule{UID: owner, GID: statefile.AnyGroup, Mode: 0o750})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}
