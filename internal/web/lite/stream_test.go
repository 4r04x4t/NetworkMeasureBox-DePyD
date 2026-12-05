package lite

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// events reads Server-Sent Events from a stream.
type events struct {
	t  *testing.T
	br *bufio.Reader
}

// next gives the next event (name, data) or comment (name "").
func (e events) next() (name, data string) {
	e.t.Helper()
	for {
		line, err := e.br.ReadString('\n')
		if err != nil {
			e.t.Fatalf("stream ended: %v", err)
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case line == ":":
			return "", ":"
		case line == "" && (name != "" || data != ""):
			return name, data
		}
	}
}

// catchUp reads the first events of a stream: one per asked topic, in order.
func (e events) catchUp(topics ...string) {
	e.t.Helper()
	for _, want := range topics {
		if name, data := e.next(); name != want || !json.Valid([]byte(data)) {
			e.t.Fatalf("catch-up: event %q %q, want %s", name, data, want)
		}
	}
}

// untilMem reads events up to the mem topic; the line and outage events before it must be the
// base record's (the line up again, no open outage).
func (e events) untilMem() {
	e.t.Helper()
	for name, data := e.next(); name != TopicMem; name, data = e.next() {
		if name == TopicLine && !strings.Contains(data, `"up"`) || name == TopicOutage && strings.Contains(data, "current") {
			e.t.Fatalf("unexpected %s %s", name, data)
		}
	}
}

func (b *bed) openStream(topics string) (net.Conn, events) {
	b.t.Helper()
	c := b.dial("127.0.0.1:40004")
	_, _ = io.WriteString(c, "GET /api/stream?topics="+topics+" HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
	br := bufio.NewReader(c)
	r := readResponse(b.t, br, true)
	if r.status != 200 || r.header["content-type"] != "text/event-stream" || r.header["cache-control"] != "no-store" {
		b.t.Fatalf("stream: %d %v", r.status, r.header)
	}
	return c, events{b.t, br}
}

// with changes the fixture record's details.
func with(t *testing.T, raw []byte, change func(details map[string]any, rec map[string]any)) []byte {
	t.Helper()
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	change(rec["details"].(map[string]any), rec)
	out, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// RTWEB-R4: one stream; first every asked topic's current value, then only what changed; the
// mem topic at most every 30 s; nothing is watched while no stream is open.
func TestStreamSendsChangesOnly(t *testing.T) {
	b := newBed(t, nil)
	if b.get("/api/status"); b.watches.Load() != 0 {
		t.Fatal("the server watches the daemon without a stream")
	}
	c, ev := b.openStream("line,outage,mem")
	ev.catchUp(TopicLine, TopicOutage, TopicMem)
	base := fixtureRecord(t)
	// the same record again, then one that differs only in uptime and memory (the mem topic,
	// held back), then one whose line is down: only that last change may arrive
	b.publish(base)
	b.publish(with(t, base, func(d, rec map[string]any) {
		d["uptime_s"], d["rss_kb"], rec["as_of_ts"] = 4105, 4800, int64(1795874590000)
	}))
	down := with(t, base, func(d, _ map[string]any) {
		d["line"], d["outage_current"] = "down", "2026-11-28T14:03:00Z all_targets_lost lost_timeout 40 lost_unsendable 2"
	})
	b.publish(down)
	if name, data := ev.next(); name != TopicLine || data != `{"state":"down","since_ts":1795874580000}` {
		t.Fatalf("first change: %s %s", name, data)
	}
	if name, data := ev.next(); name != TopicOutage || !strings.Contains(data, `"current":{"start_ts":1795874580000,"cause":"all_targets_lost","lost":42}`) {
		t.Fatalf("second change: %s %s", name, data)
	}
	b.publish(down) // nothing new: the next thing on the wire is the heartbeat
	waitFor(t, "the stream to idle", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.subs[0]) == 0 })
	// The unchanged record still runs one empty write under a write timer that may be pending
	// now; one heartbeat-long step would fire it and close the stream (stepClear).
	never := func() bool { return false }
	for d := defaultHeartbeat; d > 0; d -= min(d, writeTimeout-time.Second) {
		b.stepClear(t, d, never)
	}
	if name, data := ev.next(); name != "" || data != ":" {
		t.Fatalf("after an unchanged record: %s %s, want the heartbeat comment", name, data)
	}
	// 30 s later the mem topic is due again
	b.publish(with(t, base, func(d, _ map[string]any) { d["uptime_s"] = 4140 }))
	ev.untilMem()
	if n, s := b.srv.Conns(); n != 1 || s != 1 {
		t.Errorf("conns %d streams %d", n, s)
	}
	_ = c.Close()
	waitFor(t, "the stream to end", func() bool { _, s := b.srv.Conns(); return s == 0 && b.stops.Load() == 1 })
}

// The stream's refusals and bounds: unknown or repeated topics, and no more than MaxStreams.
func TestStreamRefusals(t *testing.T) {
	b := newBed(t, func(c *Config) { c.MaxStreams = 1 })
	for _, q := range []string{"", "?topics=", "?topics=nope", "?topics=line,line", "?topics=line,,mem", "?topic=line"} {
		if r := b.get("/api/stream" + q); r.status != 400 {
			t.Errorf("%q: %d, want 400", q, r.status)
		}
	}
	if b.watches.Load() != 0 {
		t.Error("a refused stream watched the daemon")
	}
	_, ev := b.openStream("line")
	ev.next()
	if r := b.get("/api/stream?topics=line"); r.status != 503 || !strings.Contains(string(r.body), `"key":"error.busy"`) {
		t.Errorf("second stream: %d %s", r.status, r.body)
	}
}
