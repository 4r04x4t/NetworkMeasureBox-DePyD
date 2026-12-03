//go:build !router

package server_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/status"
	"nmb/internal/web/server"
)

// feed is a made-up topic source: the test gives its values; it counts how often it was started
// and how many of its runs are live.
type feed struct {
	mu     sync.Mutex
	emit   func(json.RawMessage)
	starts atomic.Int64
	live   atomic.Int64
}

func (f *feed) topic(name string) server.Topic {
	return server.Topic{Name: name, Watch: func(ctx context.Context, emit func(json.RawMessage)) {
		f.starts.Add(1)
		f.live.Add(1)
		defer f.live.Add(-1)
		f.mu.Lock()
		f.emit = emit
		f.mu.Unlock()
		<-ctx.Done()
	}}
}

func (f *feed) send(t *testing.T, v string) {
	t.Helper()
	waitFor(t, "the source runs", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.emit != nil })
	f.mu.Lock()
	emit := f.emit
	f.mu.Unlock()
	emit(json.RawMessage(v))
}

type sse struct {
	t    *testing.T
	c    net.Conn
	resp *http.Response
	r    *bufio.Reader
}

type sseEvent struct {
	topic, data string
	id          uint64
}

// openStream opens /api/stream as session ses; extra headers are added.
func (b *bed) openStream(ses session, query string, extra ...string) (*sse, answer) {
	b.t.Helper()
	return b.openStreamFrom(client, ses, query, extra...)
}

func (b *bed) openStreamFrom(remote string, ses session, query string, extra ...string) (*sse, answer) {
	b.t.Helper()
	c := b.dial(loopback, remote)
	raw := rawRequest(req{target: "/api/stream?" + query, headers: append(ses.headers(), extra...)})
	go func() { _, _ = io.WriteString(c, raw) }()
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: "GET"})
	if err != nil {
		b.t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		_ = c.Close()
		return nil, answer{status: resp.StatusCode, header: resp.Header, body: body}
	}
	s := &sse{t: b.t, c: c, resp: resp, r: bufio.NewReader(resp.Body)}
	return s, answer{status: 200, header: resp.Header}
}

// next reads the next event (comments and retry lines are skipped).
func (s *sse) next() sseEvent {
	s.t.Helper()
	var e sseEvent
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			s.t.Fatalf("stream: %v", err)
		}
		line = strings.TrimSuffix(line, "\n")
		name, val, _ := strings.Cut(line, ": ")
		switch {
		case line == "" && e.topic != "":
			return e
		case name == "event":
			e.topic = val
		case name == "id":
			e.id, _ = strconv.ParseUint(val, 10, 64)
		case name == "data":
			e.data = val
		}
	}
}

// nextComment reads until a comment line.
func (s *sse) nextComment() {
	s.t.Helper()
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			s.t.Fatalf("stream: %v", err)
		}
		if strings.HasPrefix(line, ":") {
			return
		}
	}
}

// ended: the server closed the stream.
func (s *sse) ended() bool {
	_, err := io.Copy(io.Discard, s.r)
	return err == nil
}

func (s *sse) close() { _ = s.c.Close() }

func wantEvent(t *testing.T, e sseEvent, topic, data string) {
	t.Helper()
	if e.topic != topic || e.data != data {
		t.Fatalf("event %s %s, want %s %s", e.topic, e.data, topic, data)
	}
}

// tick moves the fake clock once every stream write has been taken by its client. A client
// that reads in a goroutine of its own may lag behind a test that steps the clock in a loop;
// 60 stepped seconds with a write still pending are, for the server, a client that read
// nothing for 60 s, and it drops the stream (KF-0111) as it must. Tests that want that drop
// step the clock with b.clk.Advance directly.
func (b *bed) tick(d time.Duration) {
	b.t.Helper()
	waitFor(b.t, "every stream write taken", func() bool { return server.StreamWrites(b.srv) == 0 })
	b.clk.Advance(d)
}

func streamBed(t *testing.T, edit func(*server.Config), topics ...server.Topic) *bed {
	t.Helper()
	return newBedTuned(t, edit, func(s *server.Server) {
		for _, tp := range topics {
			if err := s.RegisterTopic(tp); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// REQ-RM-0042: a topic is sent only when its value changed, at most once a second; the newest
// waiting value wins.
func TestStreamChangesOnly(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	s, a := b.openStream(b.signIn(), "topics=speed")
	want(t, "stream", a, 200, "")
	if ct := a.header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	f.send(t, `{"v": 1}`)
	e1 := s.next()
	wantEvent(t, e1, "speed", `{"v":1}`)
	f.send(t, `{"v":1}`) // the same value: no event
	f.send(t, `{"v":2}`) // within the second: waits
	f.send(t, `{"v":3}`) // replaces the waiting value
	b.tick(time.Second)
	e2 := s.next()
	wantEvent(t, e2, "speed", `{"v":3}`)
	if e2.id != e1.id+1 {
		t.Fatalf("ids %d then %d: an event was sent between", e1.id, e2.id)
	}
	b.tick(time.Second)
	f.send(t, `{"v":3}`)
	f.send(t, `{"v":4}`) // a second later: at once
	wantEvent(t, s.next(), "speed", `{"v":4}`)
	f.send(t, `[1]`) // not an object: refused, counted
	f.send(t, `{"v":5}`)
	b.tick(time.Second)
	wantEvent(t, s.next(), "speed", `{"v":5}`)
	if b.noticed(server.NoticeTopicBad) != 1 {
		t.Fatal("the refused value was not counted")
	}
	b.tick(15 * time.Second)
	s.nextComment() // the 15-s keep-alive
	s.close()
}

// REQ-RM-0042, roadmap 4.4A point 4: no source runs while nobody subscribes; streams share one
// run; it stops with the last stream and a new stream does not get the old value.
func TestNoWorkWithoutSubscriber(t *testing.T) {
	f, other := &feed{}, &feed{}
	b := streamBed(t, nil, f.topic("speed"), other.topic("trace"))
	ses := b.signIn()
	if f.starts.Load() != 0 || other.starts.Load() != 0 {
		t.Fatal("a source started without a stream")
	}
	s1, _ := b.openStream(ses, "topics=speed")
	s2, _ := b.openStream(ses, "topics=speed")
	f.send(t, `{"v":1}`)
	s1.next()
	s2.next()
	if f.starts.Load() != 1 || other.starts.Load() != 0 {
		t.Fatalf("starts %d and %d, want 1 and 0", f.starts.Load(), other.starts.Load())
	}
	s1.close()
	s2.close()
	waitFor(t, "the source stops", func() bool { return f.live.Load() == 0 && b.srv.Streams() == 0 })
	f.mu.Lock()
	f.emit = nil
	f.mu.Unlock()
	s3, _ := b.openStream(ses, "topics=speed")
	f.send(t, `{"v":2}`)
	wantEvent(t, s3.next(), "speed", `{"v":2}`) // not the old {"v":1} first
	s3.close()
}

// REQ-RM-0042: Last-Event-ID resumes from the ring; an id the ring no longer holds, or a bad
// form, starts with the current values.
func TestLastEventID(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	ses := b.signIn()
	keep, _ := b.openStream(ses, "topics=speed") // keeps the source running
	go func() { _, _ = io.Copy(io.Discard, keep.r) }()
	s, _ := b.openStream(ses, "topics=speed")
	f.send(t, `{"v":1}`)
	first := s.next()
	s.close()
	for v := 2; v <= 3; v++ {
		b.tick(time.Second)
		f.send(t, `{"v":`+strconv.Itoa(v)+`}`)
	}
	id := strconv.FormatUint(first.id, 10)
	r, _ := b.openStream(ses, "topics=speed", "Last-Event-ID: "+id)
	wantEvent(t, r.next(), "speed", `{"v":2}`)
	wantEvent(t, r.next(), "speed", `{"v":3}`)
	r.close()
	for _, bad := range []string{"x1", "+1", "1.0", "9007199254740992", "123456789012345678901"} {
		r, _ := b.openStream(ses, "topics=speed", "Last-Event-ID: "+bad)
		wantEvent(t, r.next(), "speed", `{"v":3}`) // the current value only
		r.close()
	}
	for v := 4; v < 4+256; v++ {
		b.tick(time.Second)
		f.send(t, `{"v":`+strconv.Itoa(v)+`}`)
	}
	waitFor(t, "a free slot", func() bool {
		if b.noticed(server.NoticeStalled) != 0 {
			t.Fatal("the drained stream was dropped as stalled: the clock ran ahead of its reader")
		}
		return b.srv.Streams() == 1
	})
	r, _ = b.openStream(ses, "topics=speed", "Last-Event-ID: "+id)
	wantEvent(t, r.next(), "speed", `{"v":259}`)
	r.close()
	keep.close()
}

func FuzzLastEventID(f *testing.F) {
	for _, s := range []string{"", "0", "1", "9007199254740991", "9007199254740992", "18446744073709551616", "-1", "1e3", "01"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		n, ok := server.ParseEventID(s)
		if !ok {
			return
		}
		if len(s) == 0 || len(s) > 20 || n > 1<<53-1 || strings.Trim(s, "0123456789") != "" {
			t.Fatalf("%q taken as %d", s, n)
		}
		if strconv.FormatUint(n, 10) != strings.TrimLeft(s, "0") && n != 0 {
			t.Fatalf("%q read as %d", s, n)
		}
	})
}

// KF-0278, F-04e 4.11 class s: 4 streams per session, 16 in all; bad topics are refused.
func TestStreamCaps(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	var open []*sse
	for i := 0; i < 4; i++ {
		ses := b.signIn()
		for j := 0; j < 4; j++ {
			s, a := b.openStreamFrom("127.0.0."+strconv.Itoa(10+i*4+j)+":40000", ses, "topics=speed")
			want(t, "stream", a, 200, "")
			open = append(open, s)
		}
		if i == 0 {
			_, a := b.openStream(ses, "topics=speed")
			want(t, "fifth stream of a session", a, 429, server.CodeRateLimited)
		}
	}
	_, a := b.openStream(b.signIn(), "topics=speed")
	want(t, "seventeenth stream", a, 429, server.CodeRateLimited)
	open[0].close()
	waitFor(t, "a free slot", func() bool { return b.srv.Streams() == 15 })
	ses := b.signIn()
	s, a := b.openStream(ses, "topics=speed")
	want(t, "stream after one closed", a, 200, "")
	s.close()
	for _, q := range []string{"", "topics=", "topics=nope", "topics=speed,speed", "topics=speed&x=1"} {
		_, a := b.openStream(ses, q)
		want(t, "stream ?"+q, a, 400, "")
	}
	want(t, "stream without a session", b.get("/api/stream?topics=speed"), 401, server.CodeUnauthenticated)
	for _, s := range open[1:] {
		s.close()
	}
}

// A stream ends when its session ends (checked at least every 15 s).
func TestStreamEndsWithSession(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	ses := b.signIn()
	s, _ := b.openStream(ses, "topics=speed")
	want(t, "logout", b.post("/api/auth/logout", "", ses.headers()...), 200, "")
	b.tick(15 * time.Second)
	if !s.ended() {
		t.Fatal("the stream did not end")
	}
	waitFor(t, "the slot is free", func() bool { return b.srv.Streams() == 0 && f.live.Load() == 0 })
}

// KF-0111: a client that reads nothing for 60 s is dropped and its slot freed.
func TestStalledReaderDropped(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	s, _ := b.openStream(b.signIn(), "topics=speed")
	f.send(t, `{"v":"`+strings.Repeat("x", 32<<10)+`"}`) // the client reads none of it
	waitFor(t, "a write waits for the client", func() bool { return server.StreamWrites(b.srv) == 1 })
	b.clk.Advance(59 * time.Second)
	if b.srv.Streams() != 1 {
		t.Fatal("dropped before 60 s")
	}
	b.clk.Advance(time.Second)
	waitFor(t, "the stalled stream is dropped", func() bool { return b.srv.Streams() == 0 })
	if b.noticed(server.NoticeStalled) != 1 {
		t.Fatal("the drop was not counted")
	}
	s.close()
}

// KF-0243: the status topic streams the records the component published; opening streams and
// keep-alives compute nothing.
func TestStatusFromCache(t *testing.T) {
	var levels atomic.Int64
	var pub *status.Publisher
	b := newBedTuned(t, nil, func(s *server.Server) {
		var err error
		pub, err = status.NewPublisher(status.Options{Clock: server.ClockOf(s), Component: "netd", MaxAge: 5 * time.Second,
			LastRestart: status.Restart{Reason: "first_start", TS: 1}, Level: func() (string, int64, bool) {
				levels.Add(1)
				return "info", 0, false
			}})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RegisterTopic(server.StatusTopic(pub)); err != nil {
			t.Fatal(err)
		}
	})
	if err := pub.Publish(status.Update{State: status.StateOK}); err != nil {
		t.Fatal(err)
	}
	ses := b.signIn()
	s, _ := b.openStream(ses, "topics=status")
	rec, _ := pub.Record()
	wantEvent(t, s.next(), "status", string(rec))
	s2, _ := b.openStream(ses, "topics=status")
	wantEvent(t, s2.next(), "status", string(rec))
	before := levels.Load()
	for i := 0; i < 3; i++ {
		b.tick(15 * time.Second)
		s.nextComment()
		s2.nextComment()
	}
	if got := levels.Load() - before; got != 0 {
		t.Fatalf("%d records were made without a publish", got)
	}
	b.tick(time.Second)
	if err := pub.Publish(status.Update{State: status.StateDegraded}); err != nil {
		t.Fatal(err)
	}
	e := s.next()
	if e.topic != "status" || !strings.Contains(e.data, `"state":"degraded"`) {
		t.Fatalf("event %+v", e)
	}
	s.close()
	s2.close()
}

func TestRegisterTopic(t *testing.T) {
	b := newBed(t, nil)
	b.get("/api/health") // the server serves
	if err := b.srv.RegisterTopic((&feed{}).topic("late")); err == nil {
		t.Fatal("a topic was added after Serve")
	}
	f := &feed{}
	b2 := newBedTuned(t, nil, func(s *server.Server) {
		for _, tp := range []server.Topic{{Name: "Bad", Watch: f.topic("x").Watch}, {Name: "nowatch"},
			{Name: "fast", Every: time.Millisecond, Watch: f.topic("x").Watch}} {
			if err := s.RegisterTopic(tp); err == nil {
				t.Errorf("topic %q was taken", tp.Name)
			}
		}
		if s.RegisterTopic(f.topic("ok")) != nil || s.RegisterTopic(f.topic("ok")) == nil {
			t.Error("a topic name was taken twice or not once")
		}
	})
	_ = b2
}

// Slot release when the client goes (the verifier's suspicion of a leak): the server is
// blocked in a write the client never takes, then the client closes; or the stream waits
// between events. In both cases the slot and the source are freed without the clock moving.
func TestSlotFreedWhenClientGone(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	ses := b.signIn()
	s, _ := b.openStream(ses, "topics=speed")
	f.send(t, `{"v":"`+strings.Repeat("x", 32<<10)+`"}`)
	waitFor(t, "the write waits for the client", func() bool { return server.StreamWrites(b.srv) == 1 })
	s.close()
	waitFor(t, "the slot is freed (blocked write)", func() bool { return b.srv.Streams() == 0 && f.live.Load() == 0 })
	idle, _ := b.openStream(ses, "topics=speed")
	waitFor(t, "the stream waits", func() bool { return b.srv.Streams() == 1 && server.StreamWrites(b.srv) == 0 })
	idle.close()
	waitFor(t, "the slot is freed (between events)", func() bool { return b.srv.Streams() == 0 && f.live.Load() == 0 })
	if b.noticed(server.NoticeStalled) != 0 {
		t.Fatal("a closed client was counted as stalled")
	}
}
