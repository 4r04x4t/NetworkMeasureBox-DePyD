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
	ringSize       = 256
	defaultEvery   = time.Second
	maxTopicBytes  = 64 << 10
	maxTopics      = 32
	NoticeTopicBad = "web_topic_value_refused" // a source gave a value that is not one JSON object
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

	mu     sync.Mutex
	topics map[string]*topicState
	seq    uint64
	ring   [ringSize]event
	wake   chan struct{} // closed and replaced on every new event
	starts int64         // Watch calls, for the tests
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
		h.starts++
		go ts.t.Watch(ctx, func(v json.RawMessage) { h.emit(ts, ctx, v) })
	}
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
	}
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
	h.ring[h.seq%ringSize] = event{seq: h.seq, topic: ts.t.Name, data: data}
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
	held := h.seq < ringSize || seq >= h.seq-ringSize
	if resume && seq <= h.seq && held {
		for n := seq + 1; n <= h.seq; n++ {
			if e := h.ring[n%ringSize]; want[e.topic] {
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

func (h *hub) running() (starts int64, live int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ts := range h.topics {
		if ts.subs > 0 {
			live++
		}
	}
	return h.starts, live
}
