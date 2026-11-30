package queue

import (
	"fmt"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/watch"
	"nmb/internal/testbed/host"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

var t0 = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func key(i int) string { return t0.Add(time.Duration(i) * time.Minute).Format(time.RFC3339) }

func start(i int) watch.Event {
	return watch.Event{Kind: watch.OutageStart, Key: key(i), Start: t0.Add(time.Duration(i) * time.Minute), TimesKnown: true}
}

func end(i int, d time.Duration) watch.Event {
	e := start(i)
	e.Kind, e.Duration = watch.OutageEnd, d
	return e
}

func speed(k string) watch.Event { return watch.Event{Kind: watch.Speed, Key: k, Status: "ok"} }

// drain is the queue's content in sending order: kind:key per copy.
func drain(q *Queue) []string {
	var out []string
	for {
		ev, chat, ok := q.Head()
		if !ok {
			return out
		}
		out = append(out, fmt.Sprintf("%d:%s>%d", ev.Kind, ev.Key, chat))
		q.Done()
	}
}

// B-R17: 16 events at most; the oldest is dropped when full, and counted.
func TestQueueBound(t *testing.T) {
	clk := tclock.New(t0, nil)
	q := New([]int64{bottest.ChatA})
	for i := range Cap {
		if d := q.Push(start(i), clk.Mono()); d != 0 {
			t.Fatalf("dropped at %d", i)
		}
	}
	if d := q.Push(start(Cap), clk.Mono()); d != 1 || q.Len() != Cap {
		t.Fatalf("dropped %d, length %d", d, q.Len())
	}
	got := drain(q)
	if len(got) != Cap || got[0] != "1:"+key(1)+">4242" || got[Cap-1] != "1:"+key(Cap)+">4242" {
		t.Errorf("content %v", got)
	}
	if _, _, ok := q.Head(); ok || q.Len() != 0 {
		t.Error("not empty after the drain")
	}
	q.Done() // on an empty queue: nothing
}

// B-R17 (the lost outage-start message of brief 3.2): a start and its end that both wait become
// one event in the start's place; a start that was sent to a chat already is not replaced.
func TestStartAndEndCoalesce(t *testing.T) {
	clk := tclock.New(t0, nil)
	q := New([]int64{bottest.ChatA, bottest.ChatB})
	q.Push(speed("a"), clk.Mono())
	q.Push(start(1), clk.Mono())
	q.Push(start(2), clk.Mono())
	if d := q.Push(end(1, 90*time.Second), clk.Mono()); d != 0 || q.Len() != 3 {
		t.Fatalf("after the end: dropped %d, length %d", d, q.Len())
	}
	want := []string{"3:a>4242", "3:a>4243", "2:" + key(1) + ">4242", "2:" + key(1) + ">4243", "1:" + key(2) + ">4242", "1:" + key(2) + ">4243"}
	if got := drain(q); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("content %v, want %v", got, want)
	}
	// the start reached the first chat: the end is a message of its own for both chats
	q = New([]int64{bottest.ChatA, bottest.ChatB})
	q.Push(start(1), clk.Mono())
	q.Head()
	q.Done()
	q.Push(end(1, time.Minute), clk.Mono())
	want = []string{"1:" + key(1) + ">4243", "2:" + key(1) + ">4242", "2:" + key(1) + ">4243"}
	if got := drain(q); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("after a partly sent start: %v, want %v", got, want)
	}
	// an end of another outage replaces nothing; a newer speed result replaces the older one
	q = New([]int64{bottest.ChatA})
	q.Push(start(1), clk.Mono())
	q.Push(speed("a"), clk.Mono())
	q.Push(end(2, time.Minute), clk.Mono())
	q.Push(speed("b"), clk.Mono())
	want = []string{"1:" + key(1) + ">4242", "3:b>4242", "2:" + key(2) + ">4242"}
	if got := drain(q); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("replacing: %v, want %v", got, want)
	}
}

// B-R17: an event older than 24 h is dropped at the head, and counted; one of exactly 24 h stays.
func TestOldEventsDropped(t *testing.T) {
	clk := tclock.New(t0, nil)
	q := New([]int64{bottest.ChatA})
	q.Push(start(1), clk.Mono())
	clk.Advance(time.Hour)
	q.Push(start(2), clk.Mono())
	clk.Advance(MaxAge - time.Hour)
	if d := q.Expire(clk.Mono()); d != 0 {
		t.Fatalf("dropped %d at exactly 24 h", d)
	}
	clk.Advance(time.Nanosecond)
	if d := q.Expire(clk.Mono()); d != 1 || q.Len() != 1 {
		t.Fatalf("dropped %d, length %d", d, q.Len())
	}
	clk.Advance(time.Hour)
	if d := q.Expire(clk.Mono()); d != 1 || q.Len() != 0 {
		t.Fatalf("dropped %d, length %d", d, q.Len())
	}
	if d := q.Expire(clk.Mono()); d != 0 {
		t.Error("dropped from an empty queue")
	}
}

// Brief 5.5: more than 3 waiting outage ends become one event with their count, the first and
// the last start and the sum of their lengths; 3 stay as they are.
func TestMergeEnds(t *testing.T) {
	clk := tclock.New(t0, nil)
	q := New([]int64{bottest.ChatA, bottest.ChatB})
	q.Push(speed("a"), clk.Mono())
	for i := 1; i <= 3; i++ {
		q.Push(end(i, time.Duration(i)*time.Minute), clk.Mono())
	}
	if q.Merge() || q.Len() != 4 {
		t.Fatal("3 ends merged")
	}
	q.Push(start(9), clk.Mono())
	unknown := end(4, 4*time.Minute)
	unknown.TimesKnown = false
	q.Push(unknown, clk.Mono())
	if !q.Merge() || q.Len() != 3 {
		t.Fatalf("4 ends not merged: length %d", q.Len())
	}
	q.Head()
	q.Done()
	q.Done() // the speed result went to both chats
	ev, chat, ok := q.Head()
	if !ok || ev.Kind != watch.OutageMany || ev.Count != 4 || ev.Duration != 10*time.Minute || chat != bottest.ChatA ||
		!ev.Start.Equal(t0.Add(time.Minute)) || !ev.Last.Equal(t0.Add(4*time.Minute)) || ev.TimesKnown {
		t.Fatalf("merged event %+v for %d", ev, chat)
	}
	want := []string{"4:" + key(1) + ">4242", "4:" + key(1) + ">4243", "1:" + key(9) + ">4242", "1:" + key(9) + ">4243"}
	if got := drain(q); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("content %v, want %v", got, want)
	}
}

// Brief 5.5: an event made by an earlier merge that still waits takes later ends in (also one
// alone), so a flapping line fills one message, not the queue; a merged event that a chat got
// already is left as it is.
func TestMergeTakesLaterEndsIn(t *testing.T) {
	clk := tclock.New(t0, nil)
	q := New([]int64{bottest.ChatA, bottest.ChatB})
	for i := 1; i <= 4; i++ {
		q.Push(end(i, time.Minute), clk.Mono())
	}
	if !q.Merge() || q.Merge() {
		t.Fatal("the first merge, or a second one with nothing new")
	}
	q.Push(end(7, 3*time.Minute), clk.Mono())
	if !q.Merge() || q.Len() != 1 {
		t.Fatalf("a later end was not taken in: length %d", q.Len())
	}
	ev, _, _ := q.Head()
	if ev.Count != 5 || ev.Duration != 7*time.Minute || !ev.Start.Equal(t0.Add(time.Minute)) || !ev.Last.Equal(t0.Add(7*time.Minute)) {
		t.Fatalf("merged event %+v", ev)
	}
	q.Done() // the first chat got it
	q.Push(end(8, time.Minute), clk.Mono())
	if q.Merge() || q.Len() != 2 {
		t.Errorf("an end was merged into an event a chat already got: length %d", q.Len())
	}
}
