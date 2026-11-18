package ipc

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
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

// peers is the test's System.ComponentOf: what the test user's uid hosts, changeable per
// connection (one user on the PC; F-06b's netns.Users gives real second users). It answers only
// for its uid (the test user's, from SO_PEERCRED; anyUID for the credential seam's made-up uids)
// and every other uid is not_found, so a server that resolves the peer by another uid than its
// credentials' is refused; asked lists the uids it was asked for.
type peers struct {
	mu     sync.Mutex
	uid    uint32
	anyUID bool
	comps  []string
	err    error
	asked  []uint32
}

func (p *peers) set(comps ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.comps, p.err = comps, nil
}

func (p *peers) unknown() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.comps, p.err = nil, errors.New("not_found")
}

func (p *peers) ComponentOf(uid uint32) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, uid)
	if !p.anyUID && uid != p.uid {
		return nil, errors.New("not_found")
	}
	return append([]string(nil), p.comps...), p.err
}

// askedFor lists the uids the server asked for.
func (p *peers) askedFor() []uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]uint32(nil), p.asked...)
}

// bed is one server on RUN/netd/ctl.sock of a throwaway layout, with a fake clock.
type bed struct {
	t       testing.TB
	clk     *fake.FakeClock
	peers   *peers
	srv     *Server
	dir     *statefile.Dir // the server's folder, also the client's handle in these tests
	runPath string
	notices chan Notice
	ctx     context.Context
}

func newBed(t *testing.T, self []string, verbs ...Verb) *bed {
	t.Helper()
	return newBedWith(t, nil, self, verbs...)
}

// newBedWith lets a test change the server's configuration (the credential seam).
func newBedWith(t testing.TB, change func(*Config), self []string, verbs ...Verb) *bed {
	t.Helper()
	p := host.Layout(t)
	run, err := p.Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	b := &bed{t: t, clk: fake.New(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC), nil), peers: &peers{uid: me()},
		runPath: run, notices: make(chan Notice, 256), ctx: tier.RealDeadline(t, 60*time.Second)}
	b.peers.set("web")
	b.dir = compDir(t, run, "netd")
	cfg := Config{Clock: b.clk, Self: self, Verbs: verbs, Peers: b.peers,
		Notice: func(n Notice) {
			select {
			case b.notices <- n:
			default:
			}
		}}
	if change != nil {
		change(&cfg)
	}
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b.srv = srv
	ln, err := Listen(b.dir, SocketName, statefile.AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return b
}

// compDir makes RUN/<comp> (0750) and opens it through the checked RUN root.
func compDir(t testing.TB, run, comp string) *statefile.Dir {
	t.Helper()
	path := filepath.Join(run, comp)
	if err := os.Mkdir(path, 0o750); err != nil {
		t.Fatal(err)
	}
	root, err := statefile.OpenRoot("RUN", run, statefile.DirRule{UID: me(), GID: statefile.AnyGroup})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	d, err := root.Sub(comp, statefile.DirRule{UID: me(), GID: statefile.AnyGroup, Mode: 0o750})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func (b *bed) target() Target { return ComponentTarget(b.dir, me()) }

// dial is a client of the bed's socket with the bed's verb limits.
func (b *bed) dial(specs ...Spec) *Client {
	b.t.Helper()
	cl, err := Dial(b.ctx, b.clk, b.target(), specs)
	if err != nil {
		b.t.Fatalf("Dial: %v", err)
	}
	b.t.Cleanup(func() { _ = cl.Close() })
	return cl
}

// quiet waits until the server holds no connection (a closed client's slot is freed when the
// server reads its end), bounded by the test's real deadline.
func (b *bed) quiet() {
	b.t.Helper()
	for {
		b.srv.mu.Lock()
		n := len(b.srv.conns)
		b.srv.mu.Unlock()
		if n == 0 {
			return
		}
		if b.ctx.Err() != nil {
			b.t.Fatalf("%d connections still open", n)
		}
		runtime.Gosched()
	}
}

// raw is a connection that writes and reads frames as bytes, for frame-level tests.
type raw struct {
	t   testing.TB
	c   *net.UnixConn
	rd  *bufio.Reader
	ctx context.Context
}

func (b *bed) raw() *raw {
	b.t.Helper()
	c, err := b.dir.DialUnix(SocketName, me())
	if err != nil {
		b.t.Fatal(err)
	}
	stop := context.AfterFunc(b.ctx, func() { _ = c.Close() }) // a hung read ends at the real deadline
	b.t.Cleanup(func() {
		stop()
		_ = c.Close()
	})
	return &raw{t: b.t, c: c, rd: bufio.NewReaderSize(c, 2<<20), ctx: b.ctx}
}

func (r *raw) send(s string) {
	r.t.Helper()
	if _, err := r.c.Write([]byte(s)); err != nil {
		r.t.Fatalf("write: %v", err)
	}
}

// line reads one frame; "" when the server closed the connection.
func (r *raw) line() string {
	r.t.Helper()
	s, err := r.rd.ReadString('\n')
	if err != nil {
		return ""
	}
	return s
}

// closed reports whether the server has closed the connection: the next read ends with an
// error before the test's real deadline (which only fails a hung test).
func (r *raw) closed() bool {
	_, err := r.rd.ReadByte()
	return err != nil && r.ctx.Err() == nil
}

// echo is a verb that answers its args.
func echo(name string, c Callers) Verb {
	return Verb{Spec: Spec{Name: name, Callers: c}, Handle: func(_ context.Context, r *Request) (any, error) {
		return r.Args, nil
	}}
}

func anyComponent() Callers { return Callers{AnyComponent: true} }
