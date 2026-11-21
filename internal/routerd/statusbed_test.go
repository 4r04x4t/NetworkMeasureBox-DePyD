package routerd

import (
	"bytes"
	"context"
	"encoding/json"
	"runtime"
	"runtime/debug"
	"sync/atomic"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/statefile"
	"nmb/internal/status"
	"nmb/internal/testbed/tier"
)

// The test bed's side of the status path (RT-1043b2): the client run in-process against the
// bed's folder, and a stand-in server for answers the real daemon never gives.

// ask runs the status client against the bed's run folder, on the bed's clock.
func (b *bed) ask(asJSON bool) (code int, out, errOut string) {
	b.t.Helper()
	return b.askWith(b.client(asJSON))
}

// client is the status client's dependencies in the bed.
func (b *bed) client(asJSON bool) StatusDeps {
	var c clock.Clock = b.clk
	if b.clock != nil {
		c = b.clock
	}
	return StatusDeps{Clock: c, Folder: b.folder(), JSON: asJSON, Scrubber: b.scrub}
}

// askWith runs the client with the given dependencies; Out and Stderr are the test's buffers.
func (b *bed) askWith(d StatusDeps) (code int, out, errOut string) {
	b.t.Helper()
	return runClient(b.t, d)
}

// runClient runs the status client once and fails the test when it does not return.
func runClient(t testing.TB, d StatusDeps) (code int, out, errOut string) {
	t.Helper()
	var o bytes.Buffer
	e := &syncBuf{}
	d.Out, d.Stderr = &o, e
	done := make(chan int, 1)
	go func() { done <- statusBody(d) }()
	select {
	case code = <-done:
	case <-tier.RealDeadline(t, waitLimit).Done():
		t.Fatal("the status client did not return")
	}
	return code, o.String(), e.String()
}

// answer is the client's JSON answer, decoded.
type answer struct {
	Known          bool           `json:"known"`
	Reason         string         `json:"reason"`
	Record         map[string]any `json:"record"`
	DetailsDropped float64        `json:"details_dropped"`
}

// details are the record's details.
func (a answer) details() map[string]any {
	d, _ := a.Record["details"].(map[string]any)
	return d
}

// record asks the daemon as JSON and decodes the answer.
func (b *bed) record() answer {
	b.t.Helper()
	_, out, errOut := b.ask(true)
	var a answer
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		b.t.Fatalf("the JSON answer %q (stderr %q): %v", out, errOut, err)
	}
	return a
}

// eventually waits until cond holds: the daemon's loop handles a tick on its own goroutine.
func (b *bed) eventually(what string, cond func() bool) {
	b.t.Helper()
	limit := tier.RealDeadline(b.t, waitLimit).Done()
	for !cond() {
		select {
		case <-limit:
			b.t.Fatalf("never happened: %s (stdout %s)", what, b.out.String())
		default:
			runtime.Gosched()
		}
	}
}

// tick moves the clock by one tick period and waits until the daemon's record shows it.
func (b *bed) tick() answer {
	b.t.Helper()
	before, _ := b.record().Record["as_of_mono"].(float64)
	b.clk.Advance(TickPeriod)
	var a answer
	b.eventually("the record is confirmed after a tick", func() bool {
		a = b.record()
		now, _ := a.Record["as_of_mono"].(float64)
		return a.Known && now > before
	})
	return a
}

// fakeBuild is build information with a revision and a commit time.
func fakeBuild() (*debug.BuildInfo, bool) {
	return &debug.BuildInfo{GoVersion: "go1.27.4", Main: debug.Module{Path: "nmb"}, Settings: []debug.BuildSetting{
		{Key: "GOARCH", Value: "mips"}, {Key: "vcs.revision", Value: "0123456789abcdef0123456789abcdef01234567"},
		{Key: "vcs.time", Value: "2026-11-20T09:00:00Z"}}}, true
}

// fakeDaemon stands in for the daemon on the bed's control socket: a server of the real
// transport whose status.get answers what the test gives it. It is what a daemon that was
// taken over, or one that hangs, looks like to the client.
type fakeDaemon struct {
	requests atomic.Int64
	srv      *ipc.Server
	dir      *statefile.Dir
}

// serveFake makes the control socket in the bed's folder and answers status.get with raw.
func (b *bed) serveFake(raw func() json.RawMessage) *fakeDaemon {
	b.t.Helper()
	dir, err := b.folder().handles()
	if err != nil {
		b.t.Fatal(err)
	}
	f := &fakeDaemon{dir: dir}
	handle := func(context.Context, *ipc.Request) (any, error) {
		f.requests.Add(1)
		return raw(), nil
	}
	f.srv, err = ipc.NewServer(ipc.Config{Clock: b.clk, Self: []string{Component}, Peers: PeerTable{b.uid: RootComponent},
		Verbs: []ipc.Verb{{Spec: ipc.Spec{Name: status.VerbGet, Callers: ipc.Callers{AnyComponent: true}}, Handle: handle}}})
	if err != nil {
		b.t.Fatal(err)
	}
	ln, err := ipc.Listen(dir, ipc.SocketName, statefile.AnyGroup)
	if err != nil {
		b.t.Fatal(err)
	}
	go func() { _ = f.srv.Serve(ln) }()
	b.t.Cleanup(f.close)
	return f
}

func (f *fakeDaemon) close() {
	_ = f.srv.Close()
	_ = f.dir.Close()
}

// goodRecord is a record of the daemon as the bed's clock stamps it now; change edits it.
func (b *bed) goodRecord(change func(rec map[string]any)) json.RawMessage {
	b.t.Helper()
	stamp, ok := b.clk.Boot()
	if !ok {
		b.t.Fatal("the bed's clock knows no boot")
	}
	rec := map[string]any{"format": "nmb-status/1", "component": "nmbd", "state": "ok", "seq": 7,
		"as_of_ts": testStart().UnixMilli(), "as_of_mono": stamp.Ms, "boot": stamp.Boot, "max_age_ms": 15000, "level": "info",
		"last_restart": map[string]any{"reason": "clean", "ts": testStart().UnixMilli()}, "errors": []any{},
		"details": map[string]any{"profile": "router", "pid": 4242}}
	if change != nil {
		change(rec)
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		b.t.Fatal(err)
	}
	return raw
}

// bootless is the bed's clock without a boot stamp (the boot id file cannot be read).
type bootless struct{ clock.Clock }

func (bootless) Boot() (clock.BootStamp, bool) { return clock.BootStamp{}, false }

// fakeInfoOnly is build information the toolchain recorded no revision in.
func fakeInfoOnly() (*debug.BuildInfo, bool) {
	return &debug.BuildInfo{GoVersion: "go1.27.4", Main: debug.Module{Path: "nmb"}}, true
}
