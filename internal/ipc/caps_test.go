package ipc

import (
	"context"
	"net"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
)

const statusGet = `{"v":1,"id":1,"verb":"status.get","args":{}}` + "\n"

// T-C03-80 (O-F04-352): the 9th connection of one uid and the 33rd connection of the socket are
// accepted and answered busy at once, then closed; the admitted ones are served. The uid of each
// connection comes from the credential seam for the total cap (the PC has one user; the per-uid
// cap uses the real SO_PEERCRED). The figures are the contract's (F-04c 3.10.1, brief 3.11.3),
// written out, not the package's constants.
func TestConnectionCaps(t *testing.T) {
	t.Run("per-uid", func(t *testing.T) {
		b := newBed(t, []string{"netd"}, emptyVerb("status.get", anyComponent()))
		capCheck(t, b, 8)
	})
	t.Run("per-socket", func(t *testing.T) {
		var mu sync.Mutex
		next := uint32(5000)
		b := newBedWith(t, func(c *Config) {
			c.Peers.(*peers).anyUID = true
			c.cred = func(*net.UnixConn) (syscall.Ucred, error) {
				mu.Lock()
				defer mu.Unlock()
				next++
				return syscall.Ucred{Uid: next}, nil
			}
		}, []string{"netd"}, emptyVerb("status.get", anyComponent()))
		capCheck(t, b, 32)
	})
}

func capCheck(t *testing.T, b *bed, limit int) {
	t.Helper()
	for i := 0; i < limit; i++ {
		r := b.raw()
		r.send(statusGet)
		if got := r.line(); got != `{"v":1,"id":1,"ok":true,"result":{}}`+"\n" {
			t.Fatalf("connection %d: %q", i+1, got)
		}
	}
	over := b.raw()
	checkError(t, over.line(), 0, CodeBusy)
	if !over.closed() {
		t.Fatal("a connection over the cap stayed open")
	}
}

// watchVerb is a stream that opens with {} and then waits for its end.
func watchVerb(name string) (Verb, chan *Stream) {
	opened := make(chan *Stream, 16)
	return Verb{Spec: Spec{Name: name, Callers: anyComponent(), Stream: true},
		HandleStream: func(ctx context.Context, _ *Request, s *Stream) error {
			if err := s.Open(nil); err != nil {
				return err
			}
			opened <- s
			<-ctx.Done()
			return nil
		}}, opened
}

// T-C03-80: at most 4 open streams per uid; the 5th is answered busy and its connection goes
// on; a closed stream frees its place.
func TestStreamCapPerUID(t *testing.T) {
	watch, opened := watchVerb("status.watch")
	b := newBed(t, []string{"netd"}, watch, emptyVerb("status.get", anyComponent()))
	var streams []*raw
	for i := 0; i < 4; i++ {
		r := b.raw()
		r.send(`{"v":1,"id":2,"verb":"status.watch","args":{}}` + "\n")
		if got := r.line(); got != `{"v":1,"id":2,"ok":true,"result":{}}`+"\n" {
			t.Fatalf("stream %d: %q", i+1, got)
		}
		<-opened
		streams = append(streams, r)
	}
	fifth := b.raw()
	fifth.send(`{"v":1,"id":3,"verb":"status.watch","args":{}}` + "\n")
	checkError(t, fifth.line(), 3, CodeBusy)
	fifth.send(statusGet)
	if got := fifth.line(); got != `{"v":1,"id":1,"ok":true,"result":{}}`+"\n" {
		t.Fatalf("after a refused stream the connection does not go on: %q", got)
	}
	_ = streams[0].c.Close()
	for attempt := 0; ; attempt++ {
		fifth.send(`{"v":1,"id":4,"verb":"status.watch","args":{}}` + "\n")
		if got := fifth.line(); got == `{"v":1,"id":4,"ok":true,"result":{}}`+"\n" {
			break
		}
		if attempt > 10000 || b.ctx.Err() != nil {
			t.Fatal("a closed stream did not free its place")
		}
	}
}

// T-C03-80: a connection with no request and no stream is closed after 30 s without a frame
// (fake clock), not before; a connection that holds a speed.hold is kept; a stream is kept.
func TestIdleRule(t *testing.T) {
	t.Run("open-at-29s", func(t *testing.T) {
		b := newBed(t, []string{"speed"}, emptyVerb("status.get", anyComponent()))
		idle := b.raw()
		settle(t, b, 1) // the idle timer, nothing else
		b.clk.Advance(30*time.Second - time.Millisecond)
		idle.send(statusGet)
		if got := idle.line(); got == "" {
			t.Fatal("closed before 30 s")
		}
	})
	t.Run("closed-at-30s", func(t *testing.T) {
		b := newBed(t, []string{"speed"}, emptyVerb("status.get", anyComponent()))
		idle := b.raw()
		settle(t, b, 1)
		b.clk.Advance(30 * time.Second)
		if !idle.closed() {
			t.Fatal("an idle connection stayed open after 30 s")
		}
	})
	t.Run("held-and-stream-kept", heldAndStreamKept)
}

func heldAndStreamKept(t *testing.T) {
	hold := Verb{Spec: Spec{Name: "speed.hold", Callers: anyComponent(), HoldsConnection: true},
		Handle: func(context.Context, *Request) (any, error) { return map[string]bool{"held": true}, nil }}
	watch, opened := watchVerb("status.watch")
	b := newBed(t, []string{"speed"}, emptyVerb("status.get", anyComponent()), hold, watch)
	held := b.raw()
	held.send(`{"v":1,"id":5,"verb":"speed.hold","args":{}}` + "\n")
	if got := held.line(); got != `{"v":1,"id":5,"ok":true,"result":{"held":true}}`+"\n" {
		t.Fatalf("speed.hold: %q", got)
	}
	stream := b.raw()
	stream.send(`{"v":1,"id":6,"verb":"status.watch","args":{}}` + "\n")
	_ = stream.line()
	s := <-opened
	settle(t, b, 0) // neither connection has an idle timer
	b.clk.Advance(60 * time.Second)
	held.send(statusGet)
	if got := held.line(); got != `{"v":1,"id":1,"ok":true,"result":{}}`+"\n" {
		t.Fatalf("a held connection was closed by the idle rule: %q", got)
	}
	if err := s.Send(map[string]int{"n": 1}); err != nil {
		t.Fatalf("a stream was closed by the idle rule: %v", err)
	}
	if got := stream.line(); got != `{"v":1,"id":6,"event":{"n":1}}`+"\n" {
		t.Fatalf("event %q", got)
	}
}

// settle waits until exactly n timers are scheduled on the bed's clock (the server's own
// bookkeeping timers of an answer have ended), bounded by the test's real deadline.
func settle(t *testing.T, b *bed, n int) {
	t.Helper()
	for b.clk.Pending() != n {
		if b.ctx.Err() != nil {
			t.Fatalf("%d timers scheduled, want %d", b.clk.Pending(), n)
		}
		runtime.Gosched()
	}
}
