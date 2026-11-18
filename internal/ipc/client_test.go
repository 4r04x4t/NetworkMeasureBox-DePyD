package ipc

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"sync"
	"syscall"
	"testing"

	"nmb/internal/statefile"
)

// A client calls a verb and opens a stream; an error answer comes back as *Error.
func TestClientCallAndStream(t *testing.T) {
	refusing := Verb{Spec: Spec{Name: "log.level", Callers: anyComponent()},
		Handle: func(context.Context, *Request) (any, error) {
			return nil, NewError(CodeInvalid, "by is not an actor").WithReason("by")
		}}
	watch := countingWatch()
	b := newBed(t, []string{"netd"}, echo("status.get", anyComponent()), watch, refusing)
	cl := b.dial(watch.Spec)
	var got map[string]string
	if err := cl.Call(b.ctx, "status.get", map[string]string{"a": "b"}, &got); err != nil || got["a"] != "b" {
		t.Fatalf("Call: %v, %v", got, err)
	}
	err := cl.Call(b.ctx, "log.level", map[string]string{}, nil)
	if e, ok := err.(*Error); !ok || e.Code != CodeInvalid || e.Reason() != "by" {
		t.Fatalf("error answer %v", err)
	}
	if CodeOf(cl.Call(b.ctx, "no.verb", map[string]string{}, nil)) != CodeUnknownVerb {
		t.Fatal("unknown verb not answered unknown_verb")
	}
	var exact struct {
		Seq int `json:"seq"`
	}
	if err := cl.Call(b.ctx, "status.get", json.RawMessage(`{"seq":1,"Seq":2}`), &exact); err != nil || exact.Seq != 1 {
		t.Fatalf("a result with seq and Seq: %+v, %v; want seq 1 (the exact member)", exact, err)
	}
	streamTwoEvents(t, b, watch.Spec)
}

// countingWatch opens with seq 1 and sends seq 2 and 3.
func countingWatch() Verb {
	return Verb{Spec: Spec{Name: "status.watch", Callers: anyComponent(), Stream: true},
		HandleStream: func(ctx context.Context, _ *Request, s *Stream) error {
			if err := s.Open(map[string]int{"seq": 1}); err != nil {
				return err
			}
			for i := 2; i <= 3; i++ {
				if err := s.Send(map[string]int{"seq": i}); err != nil {
					return err
				}
			}
			<-ctx.Done()
			return nil
		}}
}

func streamTwoEvents(t *testing.T, b *bed, spec Spec) {
	t.Helper()
	sc := b.dial(spec)
	var first map[string]int
	ev, err := sc.Stream(b.ctx, "status.watch", map[string]string{}, &first)
	if err != nil || first["seq"] != 1 {
		t.Fatalf("Stream: %v, %v", first, err)
	}
	for want := 2; want <= 3; want++ {
		var e map[string]int
		if err := ev.Next(b.ctx, &e); err != nil || e["seq"] != want {
			t.Fatalf("event %v, %v; want seq %d", e, err, want)
		}
	}
	if CodeOf(sc.Call(b.ctx, "status.get", map[string]string{}, nil)) != CodeUnavailable {
		t.Fatal("a streaming connection took another request")
	}
	ctx, cancel := context.WithCancel(b.ctx)
	cancel()
	if CodeOf(ev.Next(ctx, nil)) != CodeUnavailable {
		t.Fatal("a cancelled Next did not end")
	}
}

// impostor is a socket served by the test that records whether anything was sent to it.
type impostor struct {
	ln       *net.UnixListener
	mu       sync.Mutex
	accepted int
	bytes    int
	done     chan struct{}
}

// newImpostor listens without accepting: a connection waits in its queue until serve.
func newImpostor(t *testing.T, d *statefile.Dir) *impostor {
	t.Helper()
	ln, _, err := d.ListenUnix(SocketName, SocketMode, statefile.AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	im := &impostor{ln: ln, done: make(chan struct{}, 4)}
	t.Cleanup(func() { _ = ln.Close() })
	return im
}

// queued reports whether a connection waits in the impostor's queue: connect(2) of a Unix stream
// socket returns once the connection is queued, so a client that connected before this call is
// seen here, without any wait. The connection found is closed.
func (im *impostor) queued(t *testing.T) bool {
	t.Helper()
	rc, err := im.ln.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	if err := rc.Control(func(fd uintptr) {
		nfd, _, aerr := syscall.Accept4(int(fd), syscall.SOCK_CLOEXEC) // the listener is non-blocking: EAGAIN when empty
		if aerr == nil {
			found = true
			_ = syscall.Close(nfd)
		}
	}); err != nil {
		t.Fatal(err)
	}
	return found
}

func (im *impostor) serve() {
	for {
		c, err := im.ln.Accept()
		if err != nil {
			return
		}
		go im.count(c)
	}
}

// count reads a connection to its end and records what it got.
func (im *impostor) count(c net.Conn) {
	n, _ := io.Copy(io.Discard, c)
	im.mu.Lock()
	im.accepted++
	im.bytes += int(n)
	im.mu.Unlock()
	im.done <- struct{}{}
}

// T-C03-83 (O-F04-425), unit tier: (a) an impostor socket with the right name but another
// owner than the expected one is refused by the check through the folder handle, before any
// connection: the impostor's queue holds none (the check uses the target's socket owner, not the
// server's user, which is the test user here; review rounds 1 and 2); (b) a socket swapped
// in after that check (the test's dial seam connects to the impostor without the check) is
// refused by SO_PEERCRED after connect and before any frame: the impostor receives no byte. On
// the PC every socket is the test user's, so the "other owner" is an expected uid that is not
// the test user's; two real users are F-06b's namespace tier.
func TestClientChecksTheServersUser(t *testing.T) {
	b := newBed(t, []string{"netd"}, echo("status.get", anyComponent()))
	d := compDir(t, b.runPath, "web")
	im := newImpostor(t, d)
	someoneElse := me() + 1
	_, err := Dial(b.ctx, b.clk, Target{Dir: d, Name: SocketName, Owner: someoneElse, UID: me()}, nil)
	if e, ok := err.(*Error); !ok || e.Code != CodeRefused || e.Reason() != ReasonPeerMismatch {
		t.Fatalf("(a) impostor of another owner: %v", err)
	}
	if im.queued(t) {
		t.Fatal("(a) the client connected to a socket of another owner before refusing it")
	}
	go im.serve()
	swapped := Target{UID: someoneElse, dial: func() (*net.UnixConn, error) { return d.DialUnix(SocketName, me()) }}
	_, err = Dial(b.ctx, b.clk, swapped, nil)
	if e, ok := err.(*Error); !ok || e.Code != CodeRefused || e.Reason() != ReasonPeerMismatch {
		t.Fatalf("(b) swapped socket: %v", err)
	}
	<-im.done // the refused connection was closed
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.accepted != 1 || im.bytes != 0 {
		t.Fatalf("the impostor saw %d connections and %d bytes, want 1 connection and no byte", im.accepted, im.bytes)
	}
	if cl, err := Dial(b.ctx, b.clk, b.target(), nil); err != nil {
		t.Fatalf("the genuine server: %v", err)
	} else {
		_ = cl.Close()
	}
}

// A connection over the server's cap is refused with busy at the first call (the server answers
// id 0 before it reads anything).
func TestClientSeesBusy(t *testing.T) {
	b := newBed(t, []string{"netd"}, emptyVerb("status.get", anyComponent()))
	for i := 0; i < 8; i++ {
		if err := b.dial().Call(b.ctx, "status.get", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	over := b.dial()
	if CodeOf(over.Call(b.ctx, "status.get", nil, nil)) != CodeBusy {
		t.Fatal("the 9th connection was not refused busy")
	}
}
