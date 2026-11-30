package logclient

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"nmb/internal/ipc"
	obslog "nmb/internal/obs/log"
	"nmb/internal/statefile"
	"nmb/internal/status"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func start() time.Time { return time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC) }

// passScrubber scrubs nothing (the merge client never sees raw text; the lines are scrubbed when
// written).
type passScrubber struct{}

func (passScrubber) Scrub(dst, src []byte) []byte { return append(dst, src...) }
func (passScrubber) RefusedName(string) bool      { return false }

// proc is one process's log as a source: its Core, a logger and a settable instance.
type proc struct {
	name string
	core *obslog.Core
	log  *obslog.Logger
	mu   sync.Mutex
	inst status.Instance
	fail bool
}

func newProc(t *testing.T, clk *fake.FakeClock, comp obslog.Component, pid int) *proc {
	t.Helper()
	c, err := obslog.NewCore(obslog.Options{Clock: clk, PID: pid, Scrubber: passScrubber{},
		Synced: func() bool { return true }, Settings: obslog.DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	l, err := c.Register(comp, obslog.ComponentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return &proc{name: comp.String(), core: c, log: l, inst: status.Instance{Boot: "00000001", RestartTS: int64(pid)}}
}

func (p *proc) Name() string { return p.name }

func (p *proc) Tail(_ context.Context, a Args) (obslog.Page, error) {
	p.mu.Lock()
	fail := p.fail
	p.mu.Unlock()
	if fail {
		return obslog.Page{}, context.Canceled
	}
	f := obslog.Filter{After: a.After}
	if a.Limit != nil {
		f.Limit = *a.Limit
	}
	return p.core.Tail(f), nil
}

func (p *proc) Instance(context.Context) (status.Instance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inst, nil
}

// pageOf is a page of the given lines.
func pageOf(lines []string, idx []int) obslog.Page {
	p := obslog.Page{}
	for _, i := range idx {
		p.Records = append(p.Records, []byte(lines[i]))
	}
	return p
}

func me() uint32 { return uint32(os.Getuid()) } // #nosec G115 -- a uid fits uint32

type anyPeer struct{}

func (anyPeer) ComponentOf(uint32) ([]string, error) { return []string{"web"}, nil }

// serveProc serves a process's log verbs and status.get on RUN/<comp>/ctl.sock.
func serveProc(t *testing.T, clk *fake.FakeClock, p *proc, run string) *statefile.Dir {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(run, p.name), 0o750); err != nil {
		t.Fatal(err)
	}
	root, err := statefile.OpenRoot("RUN", run, statefile.DirRule{UID: me(), GID: statefile.AnyGroup})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	dir, err := root.Sub(p.name, statefile.DirRule{UID: me(), GID: statefile.AnyGroup, Mode: 0o750})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	pub, err := status.NewPublisher(status.Options{Clock: clk, Component: p.name, MaxAge: 10 * time.Second,
		LastRestart: status.Restart{Reason: "first_start", TS: 1}, Level: p.log.LevelInForce})
	if err != nil {
		t.Fatal(err)
	}
	verbs := append(p.log.Verbs(obslog.VerbSpecs()), pub.GetVerb(ipc.Spec{Callers: ipc.Callers{AnyComponent: true}}))
	srv, err := ipc.NewServer(ipc.Config{Clock: clk, Self: []string{p.name}, Verbs: verbs, Peers: anyPeer{}})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(dir, ipc.SocketName, statefile.AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); _ = ln.Close() })
	return dir
}
