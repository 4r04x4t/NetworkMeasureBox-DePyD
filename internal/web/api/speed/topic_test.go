//go:build !router

package speed_test

import (
	"context"
	"encoding/json"
	"runtime"
	"sync"
	"testing"
	"time"

	"nmb/internal/speed/runner"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/api/speed"
	"nmb/internal/web/server"
)

// emits collects the topic's values.
type emits struct {
	mu   sync.Mutex
	vals []string
}

func (e *emits) add(v json.RawMessage) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.vals = append(e.vals, string(v))
}

func (e *emits) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.vals...)
}

func waitLen(t *testing.T, e *emits, n int) []string {
	t.Helper()
	ctx := tier.RealDeadline(t, 20*time.Second)
	for len(e.list()) < n {
		if ctx.Err() != nil {
			t.Fatalf("got %v, want %d values", e.list(), n)
		}
		runtime.Gosched()
	}
	return e.list()
}

// S02-R11 (A2): {job, latest}, nulls when none, change-only, nothing read without a subscriber.
func TestS02b_SpeedTopicShape(t *testing.T) {
	b := newBed(t)
	topic := capture(t, b.area).topics[speed.TopicName]
	if topic.Watch == nil || topic.Every != 0 {
		t.Fatalf("topic %+v", topic)
	}
	statusBefore, readsBefore := b.run.statusN, b.rows.reads
	b.clk.Advance(time.Hour)
	if b.run.statusN != statusBefore || b.rows.reads != readsBefore {
		t.Fatal("the topic read its sources with no subscriber")
	}
	ctx, cancel := context.WithCancel(context.Background())
	var e emits
	done := make(chan struct{})
	go func() { topic.Watch(ctx, e.add); close(done) }()
	vals := waitLen(t, &e, 1)
	if vals[0] != `{"job":null,"latest":null,"paused":[]}` {
		t.Fatalf("first %s", vals[0])
	}
	b.clk.Advance(3 * time.Second)
	if len(e.list()) != 1 {
		t.Fatalf("equal value sent again: %v", e.list())
	}
	// The watcher polls on its own goroutine: a tick may be read while the test changes the
	// sources, so the test waits for the value it expects, and checks every value it saw.
	b.do("POST", "/api/speedtest", `{}`)
	b.clk.Advance(time.Second)
	waitValue(t, b, &e, func(v topicSeen) bool { return v.Job != nil && v.Job.State == "running" })
	b.rows.add(okRow(7))
	b.run.finish(1, "ok", "")
	b.clk.Advance(time.Second)
	waitValue(t, b, &e, func(v topicSeen) bool { return v.Job != nil && v.Job.State == "done" })
	b.clk.Advance(2 * time.Hour)
	last := waitValue(t, b, &e, func(v topicSeen) bool { return v.Job == nil && v.Latest != nil })
	if last.Latest["id"] != float64(1) {
		t.Fatalf("latest %v", last.Latest)
	}
	noDoneWithoutRow(t, &e)
	cancel()
	<-done
}

// noDoneWithoutRow: every value with a done job also carries the job's row as the latest.
func noDoneWithoutRow(t *testing.T, e *emits) {
	t.Helper()
	for _, raw := range e.list() {
		v := seen(t, raw)
		if v.Job != nil && v.Job.State == "done" && (v.Latest == nil || v.Latest["id"] != float64(1)) {
			t.Fatalf("a done job without its row: %s", raw)
		}
	}
}

type topicSeen struct {
	Job    *server.Job    `json:"job"`
	Latest map[string]any `json:"latest"`
	Paused []struct {
		Engine  string `json:"engine"`
		UntilMs int64  `json:"until_ms"`
		Reason  string `json:"reason"`
	} `json:"paused"`
}

// M-06 follow-up: an engine in a refusal pause is in the topic with its end and reason, and
// leaves it when the pause ends.
func TestSpeedTopicPausedEngine(t *testing.T) {
	b := newBed(t)
	topic := capture(t, b.area).topics[speed.TopicName]
	ctx, cancel := context.WithCancel(context.Background())
	var e emits
	done := make(chan struct{})
	go func() { topic.Watch(ctx, e.add); close(done) }()
	waitLen(t, &e, 1)
	b.run.setPaused(runner.EnginePause{Engine: "cloudflare", UntilMs: 1_764_756_000_000, Reason: "server_refused"})
	v := waitValue(t, b, &e, func(v topicSeen) bool { return len(v.Paused) == 1 })
	if p := v.Paused[0]; p.Engine != "cloudflare" || p.UntilMs != 1_764_756_000_000 || p.Reason != "server_refused" {
		t.Fatalf("paused %+v", v.Paused)
	}
	b.run.setPaused()
	waitValue(t, b, &e, func(v topicSeen) bool { return v.Paused != nil && len(v.Paused) == 0 })
	cancel()
	<-done
}

func seen(t *testing.T, raw string) topicSeen {
	t.Helper()
	var v topicSeen
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return v
}

// waitValue moves the fake clock a second at a time until a value matches (real deadline only
// for a hung test).
func waitValue(t *testing.T, b *bed, e *emits, ok func(topicSeen) bool) topicSeen {
	t.Helper()
	ctx := tier.RealDeadline(t, 20*time.Second)
	for {
		vals := e.list()
		if len(vals) > 0 {
			if v := seen(t, vals[len(vals)-1]); ok(v) {
				return v
			}
		}
		if ctx.Err() != nil {
			t.Fatalf("not reached; values %v", vals)
		}
		b.clk.Advance(time.Second)
		runtime.Gosched()
	}
}

// S-02b r2: a job the runner finishes between the poll's two reads is never shown done with an
// older latest row (the runner stores the row before it marks the job done; the poll reads the
// job first). The change is made exactly between the reads, so the test is deterministic.
func TestS02b_SpeedTopicDoneHasRow(t *testing.T) {
	b := newBed(t)
	b.do("POST", "/api/speedtest", `{}`)
	b.rows.mu.Lock()
	b.rows.onLastID = func() {
		b.rows.add(okRow(7))
		b.run.finish(1, "ok", "")
	}
	b.rows.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	var e emits
	done := make(chan struct{})
	go func() { capture(t, b.area).topics[speed.TopicName].Watch(ctx, e.add); close(done) }()
	waitValue(t, b, &e, func(v topicSeen) bool { return v.Job != nil && v.Job.State == "done" })
	cancel()
	<-done
	for _, raw := range e.list() {
		if v := seen(t, raw); v.Job != nil && v.Job.State == "done" && v.Latest == nil {
			t.Fatalf("a done job without its row: %s", raw)
		}
	}
}
