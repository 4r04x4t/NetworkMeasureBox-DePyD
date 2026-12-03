//go:build !router

package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/web/login"
	"nmb/internal/web/server"
)

// Tests of the verify round of S-01g-3 (B1, B2 and the minors).

func bigValue(v int) string {
	return `{"v":` + strconv.Itoa(v) + `,"pad":"` + strings.Repeat("x", 60<<10) + `"}`
}

// B1, KF-0111: a resume is written one event at a time, never joined into one buffer.
func TestStreamWritesOneEventAtATime(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	ses := b.signIn()
	keep, _ := b.openStream(ses, "topics=speed")
	go func() { _, _ = io.Copy(io.Discard, keep.r) }()
	for v := 1; v <= 8; v++ {
		b.tick(time.Second)
		f.send(t, bigValue(v))
	}
	r, _ := b.openStream(ses, "topics=speed", "Last-Event-ID: 0")
	for v := 1; v <= 8; v++ {
		if e := r.next(); !strings.HasPrefix(e.data, `{"v":`+strconv.Itoa(v)+`,`) {
			t.Fatalf("event %d: %.20s", v, e.data)
		}
	}
	if got := server.LargestStreamWrite(b.srv); got > 64<<10+256 {
		t.Fatalf("one write of %d bytes: the resume was joined", got)
	}
	r.close()
	keep.close()
}

// B1, brief section 4: the ring keeps at most RingBytes of data, so a resume from the oldest
// id does not replay 256 large values (16 MiB).
func TestRingBytesCapped(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	ses := b.signIn()
	keep, _ := b.openStream(ses, "topics=speed")
	go func() { _, _ = io.Copy(io.Discard, keep.r) }()
	for v := 1; v <= 256; v++ {
		b.tick(time.Second)
		f.send(t, bigValue(v))
	}
	r, _ := b.openStream(ses, "topics=speed", "Last-Event-ID: 0")
	var bytes int
	for {
		e := r.next()
		bytes += len(e.data)
		if strings.HasPrefix(e.data, `{"v":256,`) {
			break
		}
	}
	if bytes > server.RingBytes {
		t.Fatalf("a resume replayed %d bytes, the ring keeps at most %d", bytes, server.RingBytes)
	}
	t.Logf("resume replayed %d bytes", bytes)
	r.close()
	keep.close()
}

// B2: a topic that stopped is not replayed by a resume: its old value is not current.
func TestResumeAfterTopicStopped(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	ses := b.signIn()
	s, _ := b.openStream(ses, "topics=speed")
	f.send(t, `{"v":1}`)
	s.next()
	s.close()
	waitFor(t, "the source stops", func() bool { return f.live.Load() == 0 && b.srv.Streams() == 0 })
	f.mu.Lock()
	f.emit = nil
	f.mu.Unlock()
	r, _ := b.openStream(ses, "topics=speed", "Last-Event-ID: 0")
	f.send(t, `{"v":2}`)
	wantEvent(t, r.next(), "speed", `{"v":2}`)
	r.close()
}

// A source that keeps calling emit after its run ended changes nothing; a value over 64 KiB is
// refused.
func TestStaleSourceIgnored(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	ses := b.signIn()
	s, _ := b.openStream(ses, "topics=speed")
	f.send(t, `{"v":1}`)
	s.next()
	f.mu.Lock()
	old := f.emit
	f.emit = nil
	f.mu.Unlock()
	s.close()
	waitFor(t, "the source stops", func() bool { return f.live.Load() == 0 && b.srv.Streams() == 0 })
	r, _ := b.openStream(ses, "topics=speed")
	waitFor(t, "the new run", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.emit != nil })
	old(json.RawMessage(`{"v":"stale"}`))
	f.send(t, `{"v":"`+strings.Repeat("x", 64<<10)+`"}`)
	if b.noticed(server.NoticeTopicBad) != 1 {
		t.Fatal("the value over 64 KiB was not refused")
	}
	f.send(t, `{"v":2}`)
	wantEvent(t, r.next(), "speed", `{"v":2}`)
	r.close()
}

// The topic limits: 32 topics on a server, 16 per stream.
func TestTopicLimits(t *testing.T) {
	f := &feed{}
	var names []string
	b := newBedTuned(t, nil, func(s *server.Server) {
		for i := 0; i < 32; i++ {
			n := "t" + strconv.Itoa(i)
			names = append(names, n)
			if err := s.RegisterTopic(f.topic(n)); err != nil {
				t.Fatal(err)
			}
		}
		if s.RegisterTopic(f.topic("t32")) == nil {
			t.Error("a 33rd topic was taken")
		}
	})
	ses := b.signIn()
	_, a := b.openStream(ses, "topics="+strings.Join(names[:17], ","))
	want(t, "17 topics", a, 400, server.CodePattern)
	s, a := b.openStream(ses, "topics="+strings.Join(names[:16], ","))
	want(t, "16 topics", a, 200, "")
	s.close()
}

// A source that panics ends its run, counted; the server goes on.
func TestTopicPanic(t *testing.T) {
	b := streamBed(t, nil, server.Topic{Name: "bad", Watch: func(context.Context, func(json.RawMessage)) {
		panic("source fault")
	}})
	ses := b.signIn()
	s, _ := b.openStream(ses, "topics=bad")
	waitFor(t, "the panic is counted", func() bool { return b.noticed(server.NoticeTopicPanic) == 1 })
	want(t, "health after the panic", b.get("/api/health"), 200, "")
	s.close()
}

// Close stops the sources and waits for them (at most 2 s on the server's clock); a source
// that ignores its ctx is counted as a leak once the wait ran out.
func TestTopicTeardown(t *testing.T) {
	f := &feed{}
	entered, release, slowDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	b := streamBed(t, nil, f.topic("good"), server.Topic{Name: "slow", Watch: func(ctx context.Context, _ func(json.RawMessage)) {
		<-ctx.Done()
		once.Do(func() { close(entered) })
		<-release
		close(slowDone)
	}})
	ses := b.signIn()
	s, _ := b.openStream(ses, "topics=good,slow")
	waitFor(t, "both run", func() bool { return b.srv.TopicRuns() == 2 && f.live.Load() == 1 })
	closed := make(chan struct{})
	go func() { b.srv.Close(); close(closed) }()
	<-entered
	waitFor(t, "Close waits for the slow source", func() bool {
		select {
		case <-closed:
			t.Fatal("Close returned while a source still ran")
		default:
		}
		return server.CloseWaits(b.srv)
	})
	select {
	case <-closed:
		t.Fatal("Close returned while a source still ran")
	default:
	}
	close(release) // the slow source returns: Close returns without the 2 s
	<-closed
	<-slowDone
	if f.live.Load() != 0 || b.srv.TopicRuns() != 0 {
		t.Fatalf("after Close: good runs %d, runs counted %d", f.live.Load(), b.srv.TopicRuns())
	}
	s.close()
}

func TestTopicLeakCounted(t *testing.T) {
	release := make(chan struct{})
	b := streamBed(t, nil, server.Topic{Name: "leaky", Watch: func(context.Context, func(json.RawMessage)) { <-release }})
	t.Cleanup(func() { close(release) })
	s, _ := b.openStream(b.signIn(), "topics=leaky")
	waitFor(t, "the source runs", func() bool { return b.srv.TopicRuns() == 1 })
	closed := make(chan struct{})
	go func() { b.srv.Close(); close(closed) }()
	// settle: the stream has ended (its timers are gone), Close waits; from here only the
	// close timer is the clock's to fire, and Advance removes a fired timer before it returns
	waitFor(t, "Close waits", func() bool { return server.CloseWaits(b.srv) && b.srv.Streams() == 0 })
	pending := b.clk.Pending()
	b.clk.Advance(2*time.Second - time.Nanosecond)
	if b.clk.Pending() != pending || !server.CloseWaits(b.srv) {
		t.Fatal("Close gave up before 2 s")
	}
	b.clk.Advance(time.Nanosecond)
	<-closed
	if b.srv.TopicRuns() != 1 {
		t.Fatalf("the leak was counted as %d", b.srv.TopicRuns())
	}
	s.close()
}

// The server's 60-s write timer is lifted for a stream: with a timer that has run out before
// the first byte, the stream still answers.
func TestStreamLiftsWriteTimer(t *testing.T) {
	f := &feed{}
	b := newBedTuned(t, nil, func(s *server.Server) {
		server.SetWriteTimeout(s, time.Nanosecond)
		if err := s.RegisterTopic(f.topic("speed")); err != nil {
			t.Fatal(err)
		}
	})
	b.tick(time.Second)
	ses := b.signInStream()
	s, a := b.openStream(ses, "topics=speed")
	want(t, "stream", a, 200, "")
	f.send(t, `{"v":1}`)
	wantEvent(t, s.next(), "speed", `{"v":1}`)
	s.close()
}

// signInStream logs in on a server whose write timer is too short for an ordinary answer: the
// session is made in the login package directly.
func (b *bed) signInStream() session {
	b.t.Helper()
	ans := b.login.Login(netip.MustParseAddr("127.0.0.1"), []byte(password))
	if ans.Token == "" {
		b.t.Fatal("login refused")
	}
	return session{cookie: server.CookieOf(ans.Token)}
}

// Deviation 12.2-5: an open stream does not keep an idle session alive. Each keep-alive is
// read before the clock moves on, so the stream checks its session at every step.
func TestStreamDoesNotKeepSessionAlive(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	s, _ := b.openStream(b.signIn(), "topics=speed")
	steps := int(login.IdleExpiry / (15 * time.Second))
	for i := 0; i <= steps+2; i++ {
		b.tick(15 * time.Second)
		if !s.comment() {
			if i < steps-1 {
				t.Fatalf("the stream ended after %d keep-alives, before the idle limit", i)
			}
			return
		}
	}
	t.Fatal("the stream kept the idle session alive")
}

// comment reads to the next comment line; false when the stream ended.
func (s *sse) comment() bool {
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			return false
		}
		if strings.HasPrefix(line, ":") {
			return true
		}
	}
}

// HEAD on the stream: 405, no slot taken.
func TestStreamHead405(t *testing.T) {
	f := &feed{}
	b := streamBed(t, nil, f.topic("speed"))
	ses := b.signIn()
	a := b.do(req{method: "HEAD", target: "/api/stream?topics=speed", headers: ses.headers()})
	if a.status != 405 || a.header.Get("Allow") != "GET" || b.srv.Streams() != 0 || f.starts.Load() != 0 {
		t.Fatalf("HEAD: %d Allow %q streams %d starts %d", a.status, a.header.Get("Allow"), b.srv.Streams(), f.starts.Load())
	}
}
