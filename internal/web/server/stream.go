//go:build !router

package server

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// GET /api/stream?topics=a,b (F-04e 4.12; brief D7): Server-Sent Events. The stream starts with
// every asked topic's current value, or, with a Last-Event-ID the ring still holds, with the
// events after it; then it sends each new event of its topics as the hub makes it. A comment
// line every 15 s keeps the connection; the stream ends when the client goes, the session ends,
// the client stops reading for 60 s (StallWriter) or the server closes. 4 streams per session,
// 16 in all (rate class s); more: 429 rate_limited.

const (
	RateStream        = "s"
	heartbeat         = 15 * time.Second
	maxStreamsSession = 4
	maxStreamsAll     = 16
	maxStreamTopics   = 16
	maxEventID        = 1<<53 - 1
	streamRetryMs     = "3000"
)

func (s *Server) streamRoute() Route {
	return Route{ID: "stream", Method: http.MethodGet, Pattern: "/api/stream", Role: RoleOwner, Rate: RateStream,
		Query: []Field{{Name: "topics", Kind: KindStr, Min: 1, Max: maxStreamTopics * 33, Check: s.topicList}},
		raw:   serveStream}
}

// topicList: names of registered topics, comma separated, each once, at most 16.
func (s *Server) topicList(v string) bool {
	_, ok := s.parseTopics(v)
	return ok
}

func (s *Server) parseTopics(v string) (map[string]bool, bool) {
	names := strings.Split(v, ",")
	want := map[string]bool{}
	for _, n := range names {
		if want[n] || !s.hub.known(n) {
			return nil, false
		}
		want[n] = true
	}
	return want, len(names) <= maxStreamTopics
}

// ParseEventID reads a Last-Event-ID: 1 to 20 decimal digits, a value up to 2^53-1; any other
// form is absent (false).
func ParseEventID(v string) (uint64, bool) {
	if len(v) == 0 || len(v) > 20 {
		return 0, false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil || n > maxEventID {
		return 0, false
	}
	return n, true
}

func serveStream(s *Server, x *exchange) {
	if x.r.Method == http.MethodHead { // a HEAD would hold a slot for nothing
		x.fail(&Error{Code: CodeMethodNotAllowed, Detail: "the stream takes GET only", allow: http.MethodGet})
		return
	}
	if !x.query.Has("topics") {
		x.fail(issuesError([]Issue{{Field: "topics", Code: CodeMissingField}}))
		return
	}
	want, _ := s.parseTopics(x.query.Str("topics"))
	if !s.streamSlot(x.cookie, 1) {
		x.fail(&Error{Code: CodeRateLimited, Detail: "too many live streams", RetryAfterS: ceilSeconds(heartbeat)})
		return
	}
	defer s.streamSlot(x.cookie, -1)
	h := x.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", cacheNever)
	h.Set("X-Accel-Buffering", "no")
	sw := newStallWriter(s.cfg.Clock, x.w, s.cfg.Notice, &s.writing, &s.largestWrite)
	if sw == nil {
		x.fail(errCode(CodeInternal, "the connection cannot stream"))
		return
	}
	names := make([]string, 0, len(want))
	for n := range want {
		names = append(names, n)
	}
	s.hub.join(names)
	defer s.hub.leave(names)
	st := &sseStream{s: s, x: x, sw: sw, want: want}
	st.run()
}

// streamSlot takes (+1) or gives back (-1) a stream slot of a session; false when none is free.
func (s *Server) streamSlot(cookie string, d int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d > 0 && (s.streams >= maxStreamsAll || s.streamsOf[cookie] >= maxStreamsSession) {
		return false
	}
	s.streams += d
	s.streamsOf[cookie] += d
	if s.streamsOf[cookie] == 0 {
		delete(s.streamsOf, cookie)
	}
	return true
}

// Streams is the number of open live streams (for the status and the tests).
func (s *Server) Streams() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams
}

type sseStream struct {
	s      *Server
	x      *exchange
	sw     *StallWriter
	want   map[string]bool
	cursor uint64
}

func (st *sseStream) run() {
	ticker := st.s.cfg.Clock.NewTicker(heartbeat)
	defer ticker.Stop()
	st.x.w.WriteHeader(http.StatusOK)
	if _, err := st.sw.Write([]byte("retry: " + streamRetryMs + "\n\n")); err != nil {
		return
	}
	id, resume := ParseEventID(st.x.r.Header.Get("Last-Event-ID"))
	st.cursor = id
	done := st.x.r.Context().Done()
	for {
		events, newest, wake, _ := st.s.hub.since(st.cursor, resume, st.want)
		resume = true
		if !st.alive() || !st.send(events) {
			return
		}
		st.cursor = newest
		select {
		case <-wake:
		case <-ticker.C():
			if !st.alive() {
				return
			}
			if _, err := st.sw.Write([]byte(":\n\n")); err != nil {
				return
			}
		case <-done:
			return
		}
	}
}

// alive: the session the stream was opened with still lives (Left does not count as a use, so
// an open stream does not keep an idle session alive).
func (st *sseStream) alive() bool {
	_, ok := st.s.cfg.Auth.Left(st.x.token)
	return ok
}

// send writes the events one at a time (one event's data is at most 64 KiB; a resume is never
// joined into one buffer, KF-0111).
func (st *sseStream) send(events []event) bool {
	for _, e := range events {
		head := "event: " + e.topic + "\nid: " + strconv.FormatUint(e.seq, 10) + "\ndata: "
		for _, part := range [][]byte{[]byte(head), e.data, []byte("\n\n")} {
			if _, err := st.sw.Write(part); err != nil {
				return false
			}
		}
	}
	return true
}
