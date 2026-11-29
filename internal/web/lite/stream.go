package lite

import (
	"bufio"
	"bytes"
	"net"
	"slices"
	"strings"
	"time"

	"nmb/internal/clock"
)

// The one live stream (roadmap 4.4A point 4): Server-Sent Events at /api/stream?topics=a,b.
// The first events are every asked topic's current value (the catch-up of a page that opens or
// comes back from a hidden tab); after that a topic is sent only when its value changed. While
// no stream is open the server watches nothing: the subscription to the daemon's records lives
// only as long as the connection. A comment line every heartbeat keeps the connection's write
// timer honest (a peer that is gone is found and its slot freed); it carries no data.

const (
	defaultHeartbeat = 30 * time.Second
	// defaultMemEvery: the mem topic (uptime, memory, the data's time) changes with every
	// record; it is sent at most this often.
	defaultMemEvery = 30 * time.Second
	streamHead      = "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nCache-Control: no-store\r\nConnection: close\r\n" +
		securityHeaders + "\r\nretry: 3000\n\n"
)

// stream serves one live stream until the client goes, a write fails or the server closes.
// It reports true when the connection was used as a stream (the caller ends it).
func (s *Server) stream(c net.Conn, w *bufio.Writer, req request, stopWrite func() bool) bool {
	topics, ok := askedTopics(req.query["topics"])
	if !ok || s.cfg.Source.Watch == nil {
		writeError(w, req, errBadReq)
		return false
	}
	if req.head {
		write(w, req, answer{status: 200, text: "OK", ctype: "text/event-stream", cache: cacheNever})
		return false
	}
	if !s.streamSlot(1) {
		s.notice(NoticeBusy)
		writeError(w, req, errBusy)
		return false
	}
	defer s.streamSlot(-1)
	records, stop := s.cfg.Source.Watch()
	defer stop()
	st := &streamState{s: s, c: c, w: w, topics: topics, sent: map[string][]byte{}, token: req.token}
	// the heartbeat counts from the stream's start; its ticker is made before the first write
	// timer, so that timer never outlives it unseen (a test steps the fake clock only when the
	// ticker is the one timer left)
	beat := s.cfg.heartbeat
	if beat <= 0 {
		beat = defaultHeartbeat
	}
	ticker := s.cfg.Clock.NewTicker(beat)
	defer ticker.Stop()
	stopWrite()
	if !st.flush(func() { _, _ = w.WriteString(streamHead) }) {
		return true
	}
	if view, ok := s.view(); ok && !st.send(view) {
		return true
	}
	gone := make(chan struct{})
	go watchPeer(c, gone)
	for st.step(records, gone, ticker.C()) {
	}
	return true
}

// streamSlot takes (+1) or gives back (-1) a stream slot; false when none is free.
func (s *Server) streamSlot(d int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d > 0 && s.streams >= s.cfg.MaxStreams {
		return false
	}
	s.streams += d
	return true
}

// askedTopics reads the topics parameter: known names, each once, at least one.
func askedTopics(v string) ([]string, bool) {
	if v == "" {
		return nil, false
	}
	var out []string
	for _, name := range strings.Split(v, ",") {
		if !slices.Contains(Topics(), name) || slices.Contains(out, name) {
			return nil, false
		}
		out = append(out, name)
	}
	return out, true
}

// watchPeer closes gone when the client closes the connection or sends anything (a stream's
// client has nothing more to say).
func watchPeer(c net.Conn, gone chan<- struct{}) {
	defer func() { _ = recover() }()
	var b [1]byte
	_, _ = c.Read(b[:])
	close(gone)
}

type streamState struct {
	s       *Server
	c       net.Conn
	w       *bufio.Writer
	topics  []string
	token   string // the session the stream was opened with: checked before every event
	sent    map[string][]byte
	memAt   clock.Mono
	memSent bool
}

// step waits for the next thing to do and does it; false: the stream is over. A session that
// expired or was logged out ends the stream before anything more is sent (package S-01r).
func (st *streamState) step(records <-chan []byte, gone <-chan struct{}, beat <-chan time.Time) bool {
	select {
	case <-gone:
		return false
	case raw, ok := <-records:
		return ok && st.s.cfg.Auth.Check(st.token) && st.record(raw)
	case <-beat:
		return st.s.cfg.Auth.Check(st.token) && st.flush(func() { _, _ = st.w.WriteString(":\n\n") })
	}
}

// record sends what a new record changed; a record that cannot be read changes nothing.
func (st *streamState) record(raw []byte) bool {
	view, err := BuildView(raw)
	return err != nil || st.send(view)
}

// send writes the asked topics whose value differs from the one sent last; false: the write
// failed and the stream is over.
func (st *streamState) send(view View) bool {
	return st.flush(func() {
		for _, topic := range st.topics {
			value := view[topic]
			if value == nil || bytes.Equal(st.sent[topic], value) || !st.due(topic) {
				continue
			}
			st.sent[topic] = value
			_, _ = st.w.WriteString("event: " + topic + "\ndata: ")
			_, _ = st.w.Write(value)
			_, _ = st.w.WriteString("\n\n")
		}
	})
}

// due holds the mem topic back until memEvery has passed since it was sent last.
func (st *streamState) due(topic string) bool {
	if topic != TopicMem {
		return true
	}
	every := st.s.cfg.memEvery
	if every <= 0 {
		every = defaultMemEvery
	}
	now := st.s.cfg.Clock.Mono()
	if st.memSent && now.Sub(st.memAt) < every {
		return false
	}
	st.memAt, st.memSent = now, true
	return true
}

// flush runs fill and sends what it wrote, under the write timer.
func (st *streamState) flush(fill func()) bool {
	stop := st.s.cfg.Clock.AfterFunc(writeTimeout, func() { _ = st.c.Close() })
	defer stop()
	fill()
	return st.w.Flush() == nil
}
