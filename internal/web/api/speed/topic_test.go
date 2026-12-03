//go:build !router

package speed_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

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
		time.Sleep(time.Millisecond)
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
	if vals[0] != `{"job":null,"latest":null}` {
		t.Fatalf("first %s", vals[0])
	}
	b.clk.Advance(3 * time.Second)
	if len(e.list()) != 1 {
		t.Fatalf("equal value sent again: %v", e.list())
	}
	b.do("POST", "/api/speedtest", `{}`)
	b.clk.Advance(time.Second)
	vals = waitLen(t, &e, 2)
	if !strings.Contains(vals[1], `"job":{"id":"speed-1","kind":"speed","state":"running"`) {
		t.Fatalf("job value %s", vals[1])
	}
	b.rows.add(okRow(7))
	b.run.finish(1, "ok", "")
	b.clk.Advance(time.Second)
	vals = waitLen(t, &e, 3)
	var v struct {
		Job    server.Job     `json:"job"`
		Latest map[string]any `json:"latest"`
	}
	if err := json.Unmarshal([]byte(vals[2]), &v); err != nil || v.Job.State != "done" || v.Latest["id"] != float64(1) {
		t.Fatalf("after the run %s", vals[2])
	}
	b.clk.Advance(2 * time.Hour)
	vals = waitLen(t, &e, 4)
	if !strings.HasPrefix(vals[3], `{"job":null,"latest":{"id":1,`) {
		t.Fatalf("old job still shown: %s", vals[3])
	}
	cancel()
	<-done
}
