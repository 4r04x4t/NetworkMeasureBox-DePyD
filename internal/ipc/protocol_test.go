package ipc

import (
	"bufio"
	"context"
	"io"
	"strings"
	"testing"

	"nmb/internal/statefile"
)

// scripted is a server of the test user on RUN/<comp>/ctl.sock that breaks the protocol on
// purpose: after the first request line it writes its lines as they are.
func scripted(t *testing.T, b *bed, comp string, lines ...string) Target {
	t.Helper()
	d := compDir(t, b.runPath, comp)
	ln, _, err := d.ListenUnix(SocketName, SocketMode, statefile.AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
			return
		}
		_, _ = c.Write([]byte(strings.Join(lines, "")))
		_, _ = io.Copy(io.Discard, c)
	}()
	return ComponentTarget(d, me())
}

// The client's own checks of what a server sends (review round 2, security minor 5: defence in
// depth behind the peer check; "bound every length" on the client side too): an answer to
// another id, an error body outside the API's one form, an answer over the verb's frame limit,
// an event of another stream and an event that is no object are refused; a server that keeps the
// protocol is taken (the control).
func TestClientRefusesWhatBreaksTheProtocol(t *testing.T) {
	b := newBed(t, []string{"netd"}, echo("status.get", anyComponent()))
	watch := Spec{Name: "status.watch", Callers: anyComponent(), Stream: true}
	ok := `{"v":1,"id":1,"ok":true,"result":{}}` + "\n"
	calls := map[string]struct {
		line string
		want Code
	}{
		"other-id":         {`{"v":1,"id":2,"ok":true,"result":{}}` + "\n", CodeInternal},
		"bad-error-body":   {`{"v":1,"id":1,"ok":false,"error":{"code":"nope","key":"ipc.error.nope","detail":""}}` + "\n", CodeInternal},
		"over-the-limit":   {`{"v":1,"id":1,"ok":true,"result":{"pad":"` + strings.Repeat("x", 64<<10) + `"}}` + "\n", CodeUnavailable},
		"result-no-object": {`{"v":1,"id":1,"ok":true,"result":[1]}` + "\n", CodeInternal},
	}
	for name, c := range calls {
		cl := dialTarget(t, b, scripted(t, b, "c"+strings.ReplaceAll(name, "-", ""), c.line), nil)
		if err := cl.Call(b.ctx, "status.get", nil, nil); CodeOf(err) != c.want {
			t.Fatalf("%s: %v, want %s", name, err, c.want)
		}
	}
	events := map[string]string{
		"control":         `{"v":1,"id":1,"event":{"seq":2}}` + "\n",
		"other-stream":    `{"v":1,"id":2,"event":{"seq":2}}` + "\n",
		"event-no-object": `{"v":1,"id":1,"event":[1,2]}` + "\n",
		"event-text":      `{"v":1,"id":1,"event":"text"}` + "\n",
	}
	for name, line := range events {
		cl := dialTarget(t, b, scripted(t, b, "e"+strings.ReplaceAll(name, "-", ""), ok, line), []Spec{watch})
		ev, err := cl.Stream(b.ctx, "status.watch", nil, nil)
		if err != nil {
			t.Fatalf("%s: Stream: %v", name, err)
		}
		err = ev.Next(b.ctx, nil)
		if name == "control" && err != nil || name != "control" && CodeOf(err) != CodeInternal {
			t.Fatalf("%s: Next: %v", name, err)
		}
	}
}

func dialTarget(t *testing.T, b *bed, tg Target, specs []Spec) *Client {
	t.Helper()
	cl, err := Dial(b.ctx, b.clk, tg, specs)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

// F-04c 3.10.1 ("event":{...}; review round 2, security minor 8): a stream handler's event that
// is no object is not sent; the client receives the next object event as the first.
func TestEventIsAnObject(t *testing.T) {
	sent := make(chan []error, 1)
	v := Verb{Spec: Spec{Name: "status.watch", Callers: anyComponent(), Stream: true},
		HandleStream: func(ctx context.Context, _ *Request, s *Stream) error {
			if err := s.Open(nil); err != nil {
				return err
			}
			sent <- []error{s.Send([]int{1, 2}), s.Send("text"), s.Send(map[string]int{"seq": 2})}
			<-ctx.Done()
			return nil
		}}
	b := newBed(t, []string{"netd"}, v)
	cl := b.dial(v.Spec)
	ev, err := cl.Stream(b.ctx, "status.watch", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]int
	if err := ev.Next(b.ctx, &got); err != nil || got["seq"] != 2 {
		t.Fatalf("first event %v, %v; want the object", got, err)
	}
	errs := <-sent
	if errs[0] == nil || errs[1] == nil || errs[2] != nil {
		t.Fatalf("Send of a list, a text, an object: %v", errs)
	}
}
