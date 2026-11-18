package ipc

import (
	"context"
	"errors"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/statefile"
)

// gate is a handler that reports its start and answers when released or when its ctx ends.
type gate struct {
	entered chan struct{}
	release chan struct{}
}

func newGate() gate { return gate{entered: make(chan struct{}, 4), release: make(chan struct{})} }

func (g gate) verb(name string, timeout time.Duration) Verb {
	return Verb{Spec: Spec{Name: name, Callers: anyComponent(), AnswerTimeout: timeout},
		Handle: func(ctx context.Context, _ *Request) (any, error) {
			g.entered <- struct{}{}
			select {
			case <-g.release:
				return map[string]bool{"held": true}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}}
}

// T-C03-96 (O-F04-654) and T-IPC-1 (timeouts): the answer limit is the verb's: status.get
// answering after 3 s on the fake clock is unavailable at the client and timeout at the server;
// debug.stacks (5 s) answering after 4 s is answered; speed.hold (900 s) answering after 3 s is no
// timeout; ValidateSpecs (as speccheck) refuses answer_timeout_s over 3,600.
func TestAnswerLimitPerVerb(t *testing.T) {
	gStatus, gStacks, gHold := newGate(), newGate(), newGate()
	verbs := []Verb{gStatus.verb("status.get", 0), gStacks.verb("debug.stacks", 5*time.Second),
		gHold.verb("speed.hold", 900*time.Second)}
	var specs []Spec
	for _, v := range verbs {
		specs = append(specs, v.Spec)
	}
	b := newBed(t, []string{"netd"}, verbs...)
	t.Run("status.get-after-3s", func(t *testing.T) {
		err := b.callAfter(t, specs, "status.get", gStatus, 3*time.Second, false)
		if CodeOf(err) != CodeUnavailable {
			t.Fatalf("status.get after 3 s: %v, want unavailable", err)
		}
		if !b.sawNotice("ipc_answer_timeout") {
			t.Fatal("the server did not answer timeout")
		}
	})
	t.Run("debug.stacks-after-4s", func(t *testing.T) {
		if err := b.callAfter(t, specs, "debug.stacks", gStacks, 4*time.Second, true); err != nil {
			t.Fatalf("debug.stacks after 4 s: %v", err)
		}
	})
	t.Run("speed.hold-after-3s", func(t *testing.T) {
		if err := b.callAfter(t, specs, "speed.hold", gHold, 3*time.Second, true); err != nil {
			t.Fatalf("speed.hold after 3 s: %v", err)
		}
	})
	over := Spec{Name: "speed.hold", Callers: Callers{Components: []string{"priv"}}, AnswerTimeout: 3601 * time.Second}
	if err := ValidateSpecs([]Spec{over}); err == nil {
		t.Fatal("answer_timeout_s 3601 accepted")
	}
}

// T-IPC-1 (timeouts; F-04c 3.10.1 "a client treats a timeout as unavailable"; review round 2,
// contract 3): when the server's limit passes first (its row: status.get 2 s; the client's table
// gives it 5 s, so the client's own timer cannot decide), the server's timeout answer reaches
// the client, which returns unavailable, never timeout (P-06's bridge-switch reads unavailable
// for speed.hold as "go back to previous_state_id", F-04d 4.10.4).
func TestServerTimeoutIsUnavailable(t *testing.T) {
	g := newGate()
	b := newBed(t, []string{"netd"}, g.verb("status.get", 0))
	cl := b.dial(Spec{Name: "status.get", Callers: anyComponent(), AnswerTimeout: 5 * time.Second})
	done := make(chan error, 1)
	go func() { done <- cl.Call(b.ctx, "status.get", map[string]any{}, nil) }()
	<-g.entered
	settle(t, b, 2) // the client's 5 s and the server's 2 s
	b.clk.Advance(2 * time.Second)
	err := b.result(done)
	if CodeOf(err) != CodeUnavailable {
		t.Fatalf("the server's timeout answer: %v (code %s), want unavailable", err, CodeOf(err))
	}
	if !b.sawNotice("ipc_answer_timeout") {
		t.Fatal("the server did not answer timeout")
	}
}

// callAfter calls verb, advances the fake clock by d once the handler runs, then (release) lets
// the handler answer, and returns the call's error.
func (b *bed) callAfter(t *testing.T, specs []Spec, verb string, g gate, d time.Duration, release bool) error {
	t.Helper()
	b.quiet() // the connections of the cases before are gone, with their timers
	cl := b.dial(specs...)
	defer func() { _ = cl.Close() }()
	done := make(chan error, 1)
	go func() { done <- cl.Call(b.ctx, verb, map[string]any{}, nil) }()
	select {
	case <-g.entered:
	case <-b.ctx.Done():
		t.Fatal("the handler did not start")
	}
	settle(t, b, 2) // the client's and the server's answer limits
	b.clk.Advance(d)
	if release {
		select {
		case err := <-done:
			t.Fatalf("%s answered before release: %v", verb, err)
		default:
		}
		close(g.release)
	}
	select {
	case err := <-done:
		return err
	case <-b.ctx.Done():
		t.Fatal("the call did not end")
		return nil
	}
}

func (b *bed) sawNotice(event string) bool {
	for {
		select {
		case n := <-b.notices:
			if n.Event == event {
				return true
			}
		case <-b.ctx.Done():
			return false
		}
	}
}

// T-IPC-1 (slow reader dropped): a stream client that stops reading is dropped when an event has
// not been taken for 5 s (fake clock; not at 4.999 s); the handler's Send fails and the stream's
// place is freed.
// The event is larger than any socket buffer, so the write is blocked when the clock moves. A
// reading client gets the same event whole.
func TestSlowStreamReaderDropped(t *testing.T) {
	big := strings.Repeat("e", 1400<<10)
	ready, goSend, result := make(chan struct{}, 2), make(chan struct{}, 2), make(chan error, 2)
	v := Verb{Spec: Spec{Name: "log.follow", Callers: anyComponent(), Stream: true, MaxFrame: MaxFrameLimit},
		HandleStream: func(ctx context.Context, _ *Request, s *Stream) error {
			if err := s.Open(nil); err != nil {
				return err
			}
			ready <- struct{}{}
			<-goSend
			result <- s.Send(map[string]string{"msg": big})
			<-ctx.Done()
			return nil
		}}
	b := newBed(t, []string{"netd"}, v)
	reader := b.raw()
	reader.send(`{"v":1,"id":1,"verb":"log.follow","args":{}}` + "\n")
	_ = reader.line()
	<-ready
	goSend <- struct{}{}
	if got := reader.line(); len(got) < len(big) || b.result(result) != nil {
		t.Fatalf("a reading client did not get the whole event (%d bytes)", len(got))
	}
	slow := b.raw()
	slow.send(`{"v":1,"id":2,"verb":"log.follow","args":{}}` + "\n")
	_ = slow.line()
	<-ready
	b.streaming(2)  // the server took both streams as open (its opening limit was made by then)
	settle(t, b, 0) // and that limit has ended: the next timer is the blocked write's
	goSend <- struct{}{}
	settle(t, b, 1) // the blocked write's 5 s
	b.clk.Advance(5*time.Second - time.Millisecond)
	select {
	case err := <-result:
		t.Fatalf("dropped before 5 s: %v", err)
	default:
	}
	b.clk.Advance(time.Millisecond)
	if err := b.result(result); err == nil || errors.Is(err, errStreamNotOpen) {
		t.Fatalf("Send to a client that does not read: %v, want a write error", err)
	}
	if !b.sawNotice("ipc_stream_dropped") {
		t.Fatal("no ipc_stream_dropped notice")
	}
}

// streaming waits until n of the server's connections carry an open stream. A handler opens its
// stream before the server's goroutine has made the stream's opening limit, so "no timer
// scheduled" alone can be seen before that limit exists (the gate saw that on arm v7 under QEMU:
// the opening limit was taken for the blocked write's, and the write's own limit was made after
// the clock had moved; review round 1).
func (b *bed) streaming(n int) {
	b.t.Helper()
	for {
		b.srv.mu.Lock()
		open := 0
		for c := range b.srv.conns {
			if c.isStreaming() {
				open++
			}
		}
		b.srv.mu.Unlock()
		if open >= n {
			return
		}
		if b.ctx.Err() != nil {
			b.t.Fatalf("%d streams open, want %d", open, n)
		}
		runtime.Gosched()
	}
}

// result waits for a handler's outcome, bounded by the test's real deadline.
func (b *bed) result(ch <-chan error) error {
	b.t.Helper()
	select {
	case err := <-ch:
		return err
	case <-b.ctx.Done():
		b.t.Fatal("the handler did not end")
		return nil
	}
}

// stubborn is a handler that ignores its ctx: it reports its start and returns only when the
// test calls release (once; also at the test's end, before the bed's Close waits for it).
func stubborn(name string) (Verb, chan struct{}, func()) {
	entered, gate := make(chan struct{}, 16), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	return Verb{Spec: Spec{Name: name, Callers: anyComponent()},
		Handle: func(context.Context, *Request) (any, error) {
			entered <- struct{}{}
			<-gate
			return nil, nil
		}}, entered, release
}

// Review round 1 (security): a handler that passes its answer limit and ignores its ctx keeps its
// connection's place until it returns, so a peer cannot pile up running handlers past the caps:
// after 8 timed-out calls of one uid the 9th connection is busy; once the handlers return, the
// places are free again.
func TestHungHandlerHoldsItsPlace(t *testing.T) {
	v, entered, release := stubborn("status.get")
	b := newBed(t, []string{"netd"}, v, emptyVerb("status.ping", anyComponent()))
	t.Cleanup(release) // runs before the bed's Close
	for i := 0; i < 8; i++ {
		cl := b.dial()
		done := make(chan error, 1)
		go func() { done <- cl.Call(b.ctx, "status.get", nil, nil) }()
		<-entered
		settle(t, b, 2) // the client's and the server's answer limits
		b.clk.Advance(2 * time.Second)
		if err := b.result(done); CodeOf(err) != CodeUnavailable {
			t.Fatalf("call %d: %v, want unavailable", i+1, err)
		}
		_ = cl.Close()
	}
	over := b.raw()
	_, _ = over.c.Write([]byte(`{"v":1,"id":1,"verb":"status.ping","args":{}}` + "\n")) // the server may have closed already
	checkError(t, over.line(), 0, CodeBusy)
	release()
	b.quiet()
	if err := b.dial().Call(b.ctx, "status.get", nil, nil); err != nil {
		t.Fatalf("after the handlers ended: %v", err)
	}
}

// Review round 1: Close waits for every goroutine the server started, a handler that ignores its
// ctx included (the doc's promise); it returns once that handler has.
func TestCloseWaitsForHandlers(t *testing.T) {
	v, entered, release := stubborn("status.get")
	b := newBed(t, []string{"netd"}, v)
	t.Cleanup(release) // runs before the bed's Close
	cl := b.dial()
	go func() { _ = cl.Call(b.ctx, "status.get", nil, nil) }()
	<-entered
	closed := make(chan struct{})
	go func() {
		_ = b.srv.Close()
		close(closed)
	}()
	for i := 0; i < 2000; i++ { // Close, if it did not wait, returns within these
		select {
		case <-closed:
			t.Fatal("Close returned while a handler still ran")
		default:
			runtime.Gosched()
		}
	}
	release()
	select {
	case <-closed:
	case <-b.ctx.Done():
		t.Fatal("Close did not return after the handler did")
	}
}

// A stream event over the verb's frame limit is not sent and the stream goes on (the size is
// measured after encoding, as for every frame).
func TestStreamEventOverTheLimit(t *testing.T) {
	sent := make(chan error, 2)
	v := Verb{Spec: Spec{Name: "log.follow", Callers: anyComponent(), Stream: true},
		HandleStream: func(ctx context.Context, _ *Request, s *Stream) error {
			if err := s.Open(nil); err != nil {
				return err
			}
			sent <- s.Send(map[string]string{"msg": strings.Repeat("e", 64<<10)})
			sent <- s.Send(map[string]int{"n": 1})
			<-ctx.Done()
			return nil
		}}
	b := newBed(t, []string{"netd"}, v)
	r := b.raw()
	r.send(`{"v":1,"id":1,"verb":"log.follow","args":{}}` + "\n")
	_ = r.line()
	if err := b.result(sent); !errors.Is(err, errEventTooLarge) {
		t.Fatalf("an event over 64 KiB: %v", err)
	}
	if err := b.result(sent); err != nil {
		t.Fatal(err)
	}
	if got := r.line(); got != `{"v":1,"id":1,"event":{"n":1}}`+"\n" {
		t.Fatalf("after the refused event: %q", cut(got))
	}
}

// A listener given to a server that is closed already is closed, so that clients queued on it
// are not left waiting (found by a stress run of Close during connects, review round 1).
func TestServeAfterClose(t *testing.T) {
	b := newBed(t, []string{"netd"}, emptyVerb("status.get", anyComponent()))
	d := compDir(t, b.runPath, "web")
	ln, err := Listen(d, SocketName, statefile.AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	_ = b.srv.Close()
	if err := b.srv.Serve(ln); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Serve after Close: %v", err)
	}
	if c, err := d.DialUnix(SocketName, me()); err == nil { // a closed listener refuses; an open one queues
		_ = c.Close()
		t.Fatal("the listener is still open")
	}
}

// A handler that gives up when its ctx ends at the verb's limit is answered timeout, never
// internal. When the connection's goroutine reaches its select only after the limit passed, the
// handler's end and the limit are both ready there and the select may take either (found by the
// gate on arm64 under QEMU in review round 1: TestAnswerLimitPerVerb saw no timeout). That order
// needs a slow machine; on the PC this test passes without the fix too (notes 10.2 t1), and it
// stays as the case the gate met, 20 times over.
func TestGivingUpAtTheLimitIsTimeout(t *testing.T) {
	g := newGate()
	b := newBed(t, []string{"netd"}, g.verb("status.get", 0))
	for i := 0; i < 20; i++ {
		r := b.raw()
		r.send(statusGet)
		<-g.entered
		settle(t, b, 1) // the server's answer limit (a raw connection has none of its own)
		b.clk.Advance(2 * time.Second)
		checkError(t, r.line(), 1, CodeTimeout)
		if !r.closed() {
			t.Fatal("the connection stayed open after a timeout")
		}
		b.quiet()
	}
}

// TestLateSelectIsTimeout forces the order t1 met under QEMU (gate run of round 1, step D): the
// connection's goroutine reaches its select only after the limit has passed and the handler has
// already returned ctx.Err(), so both cases are ready and the select may take either. Each must
// answer timeout and close the connection; with the done case taken alone, the handler's error
// was answered internal on a connection that stayed open.
func TestLateSelectIsTimeout(t *testing.T) {
	giveUp := Verb{Spec: Spec{Name: "status.get", Callers: anyComponent()},
		Handle: func(ctx context.Context, _ *Request) (any, error) {
			if late, ok := ctx.(*lateCtx); ok {
				defer close(late.returned)
			}
			return nil, ctx.Err()
		}}
	b := newBedWith(t, func(c *Config) { c.Clock = lateClock{c.Clock} }, []string{"netd"}, giveUp)
	for i := 0; i < 32; i++ {
		r := b.raw()
		r.send(statusGet)
		checkError(t, r.line(), 1, CodeTimeout)
		if !r.closed() {
			t.Fatal("the connection stayed open after a timeout")
		}
		b.quiet()
	}
}

// lateClock is the bed's clock whose WithTimeout (used by the server only for a call's answer
// limit) gives a limit that has ended already.
type lateClock struct{ clock.Clock }

func (lateClock) WithTimeout(parent context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	cancel()
	return &lateCtx{Context: ctx, returned: make(chan struct{})}, func() {}
}

// lateCtx is an answer limit that has passed. Its Done, which only the connection's select calls,
// waits until the handler has returned and has had the chance to hand its result over, so the
// select finds both of its cases ready.
type lateCtx struct {
	context.Context
	returned chan struct{}
}

func (c *lateCtx) Done() <-chan struct{} {
	<-c.returned
	for range 64 {
		runtime.Gosched()
	}
	return c.Context.Done()
}

func (*lateCtx) Err() error { return context.DeadlineExceeded }
