//go:build !router

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
)

// The topics of the live stream (brief D7, F-04e 4.12; REQ-RM-0042). A topic's source runs only
// while at least one stream subscribes to it: the hub starts its Watch on the first subscriber
// and cancels it when the last one leaves, so nothing is computed for a topic nobody reads. A
// value is an event only when it differs from the topic's last event, and a topic sends at most
// one event per Every (1 s unless the topic says more); a value that comes sooner waits, and
// only the newest waiting value is sent. The last ringSize events are kept for Last-Event-ID.

const (
	ringSize = 256
	// ringBytes caps the data the ring keeps (the worst case of 256 values of 64 KiB would be
	// 16 MiB, over the server's budget of brief section 4); the oldest events go first.
	ringBytes        = 1 << 20
	defaultEvery     = time.Second
	maxTopicBytes    = 64 << 10
	maxTopics        = 32
	NoticeTopicBad   = "web_topic_value_refused" // a source gave a value that is not one JSON object
	NoticeTopicPanic = "web_topic_panic"         // a source panicked; its run ended
)

var topicName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// Topic is one stream topic an area registers with RegisterTopic.
type Topic struct {
	Name string
	// Every is the least time between two events of the topic; 0 is 1 s, less than 1 s is refused.
	Every time.Duration
	// Watch runs the topic's source until ctx ends; it gives each value (one JSON object, the
	// shape of the topic's GET route) to emit. It is called in a goroutine of its own, only while
	// a stream subscribes. It should read published records, never compute per call (KF-0243).
	Watch func(ctx context.Context, emit func(json.RawMessage))
}

type event struct {
	seq   uint64
	topic string
	data  []byte
}

type topicState struct {
	t       Topic
	subs    int
	cancel  context.CancelFunc
	last    []byte // the last event's data while the topic runs; nil when it has none
	lastSeq uint64
	lastAt  clock.Mono
	sent    bool        // lastAt is set
	pending []byte      // a value waiting for its time
	timer   func() bool // stops the timer of pending
}

// hub holds the topics, the ring of recent events and the streams' wake-up signal.
type hub struct {
	clk    clock.Clock
	notice func(string)
	ctx    context.Context
	stop   context.CancelFunc

	mu      sync.Mutex
	topics  map[string]*topicState
	seq     uint64
	ring    []event // oldest first, at most ringSize events and ringBytes of data
	bytes   int
	floor   uint64        // the newest seq dropped for room: a resume needs a later id
	wake    chan struct{} // closed and replaced on every new event
	runs    sync.WaitGroup
	waiting atomic.Bool // close waits for the sources (the tests' view of the wait)
	live    int         // source runs that have not returned (a source that ignores ctx shows here)
}

func newHub(clk clock.Clock, notice func(string)) *hub {
	ctx, stop := context.WithCancel(context.Background())
	return &hub{clk: clk, notice: notice, ctx: ctx, stop: stop, topics: map[string]*topicState{}, wake: make(chan struct{})}
}

// RegisterTopic adds a stream topic; like Register, only before Serve.
func (s *Server) RegisterTopic(t Topic) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.frozen {
		return errors.New("web: the topics are frozen once the server serves")
	}
	if t.Every == 0 {
		t.Every = defaultEvery
	}
	switch {
	case !topicName.MatchString(t.Name) || t.Watch == nil:
		return errors.New("web: a topic needs a name of [a-z0-9_] and a Watch")
	case t.Every < defaultEvery:
		return errors.New("web: topic " + t.Name + ": at most one event a second")
	}
	return s.hub.add(t)
}

func (h *hub) add(t Topic) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, dup := h.topics[t.Name]; dup || len(h.topics) >= maxTopics {
		return errors.New("web: topic " + t.Name + " used twice or too many topics")
	}
	h.topics[t.Name] = &topicState{t: t}
	return nil
}

func (h *hub) known(name string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.topics[name]
	return ok
}

// join subscribes one stream to names; a topic without subscribers starts its source.
func (h *hub) join(names []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, n := range names {
		ts := h.topics[n]
		ts.subs++
		if ts.subs > 1 {
			continue
		}
		ctx, cancel := context.WithCancel(h.ctx)
		ts.cancel = cancel
		h.live++
		h.runs.Add(1)
		go h.watch(ts, ctx)
	}
}

// watch runs a topic's source; a panic of the source ends this run only (counted).
func (h *hub) watch(ts *topicState, ctx context.Context) {
	defer h.runs.Done()
	defer func() {
		h.mu.Lock()
		h.live--
		h.mu.Unlock()
	}()
	defer func() {
		if recover() != nil {
			h.notice(NoticeTopicPanic)
		}
	}()
	ts.t.Watch(ctx, func(v json.RawMessage) { h.emit(ts, ctx, v) })
}

// close ends every source run and waits for them, at most limit; it returns the runs that did
// not return (leaks of a source that ignores its ctx).
func (h *hub) close(limit time.Duration) int {
	h.stop()
	done := make(chan struct{})
	go func() { h.runs.Wait(); close(done) }()
	t := h.clk.NewTimer(limit) // the injected clock: a test sees the wait and ends it
	defer t.Stop()
	h.waiting.Store(true)
	defer h.waiting.Store(false)
	select {
	case <-done:
	case <-t.C():
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.live
}

// leave ends one stream's subscriptions; a topic left without subscribers stops and forgets its
// value, so a later subscriber never gets an old value as the current one.
func (h *hub) leave(names []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, n := range names {
		ts := h.topics[n]
		ts.subs--
		if ts.subs > 0 {
			continue
		}
		ts.cancel()
		if ts.timer != nil {
			ts.timer()
		}
		ts.cancel, ts.timer, ts.last, ts.pending, ts.sent = nil, nil, nil, nil, false
		h.forget(n)
	}
}

// forget drops a stopped topic's events from the ring: a resume never replays a value of a
// run that ended as if it were current. mu is held.
func (h *hub) forget(topic string) {
	kept := h.ring[:0]
	for _, e := range h.ring {
		if e.topic == topic {
			h.bytes -= len(e.data)
			continue
		}
		kept = append(kept, e)
	}
	clear(h.ring[len(kept):])
	h.ring = kept
}

// emit takes a value of a running source.
func (h *hub) emit(ts *topicState, ctx context.Context, v json.RawMessage) {
	trimmed := bytes.TrimSpace(v)
	if len(trimmed) == 0 || trimmed[0] != '{' || len(trimmed) > maxTopicBytes || !json.Valid(trimmed) {
		h.notice(NoticeTopicBad)
		return
	}
	var compact bytes.Buffer
	_ = json.Compact(&compact, trimmed) // one line: an SSE data field cannot hold a newline
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil { // the source outlived its subscription
		return
	}
	data := compact.Bytes()
	if ts.pending == nil && bytes.Equal(data, ts.last) {
		return
	}
	since := h.clk.Mono().Sub(ts.lastAt)
	if ts.pending != nil || (ts.sent && since < ts.t.Every) {
		ts.pending = data
		if ts.timer == nil {
			ts.timer = h.clk.AfterFunc(ts.t.Every-since, func() { h.flush(ts, ctx) })
		}
		return
	}
	h.publish(ts, data)
}

// flush sends a topic's waiting value when its time has come.
func (h *hub) flush(ts *topicState, ctx context.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	data := ts.pending
	ts.pending, ts.timer = nil, nil
	if data != nil && !bytes.Equal(data, ts.last) {
		h.publish(ts, data)
	}
}

// publish makes data the topic's next event and wakes the streams. mu is held.
func (h *hub) publish(ts *topicState, data []byte) {
	h.seq++
	h.ring = append(h.ring, event{seq: h.seq, topic: ts.t.Name, data: data})
	h.bytes += len(data)
	for len(h.ring) > ringSize || h.bytes > ringBytes {
		h.floor = h.ring[0].seq
		h.bytes -= len(h.ring[0].data)
		h.ring[0] = event{}
		h.ring = h.ring[1:]
	}
	ts.last, ts.lastSeq, ts.lastAt, ts.sent = data, h.seq, h.clk.Mono(), true
	close(h.wake)
	h.wake = make(chan struct{})
}

// since gives the events after seq of the topics in want, and the hub's newest seq. When the
// ring no longer holds every event after seq (or seq is not one the hub gave), it gives every
// wanted topic's current value instead (the start of a stream). ok is false in that case.
func (h *hub) since(seq uint64, resume bool, want map[string]bool) (out []event, newest uint64, wake <-chan struct{}, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if resume && seq <= h.seq && seq >= h.floor {
		for _, e := range h.ring {
			if e.seq > seq && want[e.topic] {
				out = append(out, e)
			}
		}
		return out, h.seq, h.wake, true
	}
	for name := range want {
		if ts := h.topics[name]; ts.last != nil {
			out = append(out, event{seq: ts.lastSeq, topic: name, data: ts.last})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out, h.seq, h.wake, false
}

// liveRuns is the number of source runs that have not returned.
func (h *hub) liveRuns() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.live
}
