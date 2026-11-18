package ipc

import (
	"errors"
	"sync"
)

// Stream states.
const (
	streamNew = iota
	streamOpen
	streamAbandoned
)

var (
	errStreamNotOpen  = errors.New("ipc: the stream is not open")
	errEventTooLarge  = errors.New("ipc: the event is over the frame limit")
	errEventNotObject = errors.New("ipc: an event is an object")
)

// Stream is the server side of one stream: Open answers the request, Send writes one event
// frame {"v":1,"id":<id>,"event":{...}}. A client that does not read for StreamWriteTimeout is
// dropped and Send fails from then on.
type Stream struct {
	c     *conn
	id    int64
	limit int

	mu     sync.Mutex
	state  int
	opened chan struct{}
}

func newStream(c *conn, id int64, limit int) *Stream {
	return &Stream{c: c, id: id, limit: limit, opened: make(chan struct{})}
}

// Open sends the answer with the stream's first result (an object; nil is {}).
func (s *Stream) Open(result any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != streamNew {
		return errStreamNotOpen
	}
	raw, err := rawResult(result)
	if err != nil || !isObject(raw) {
		return errors.New("ipc: the stream's result is not an object")
	}
	if err := s.c.writeAnswer(s.id, raw, nil, s.limit); err != nil {
		s.state = streamAbandoned
		return err
	}
	s.state = streamOpen
	close(s.opened)
	return nil
}

// Send writes one event, an object (F-04c 3.10.1: "event":{...}; nil is {}). An event that is no
// object, or over the verb's frame limit, is not sent.
func (s *Stream) Send(event any) error {
	if !s.isOpen() {
		return errStreamNotOpen
	}
	raw, err := rawResult(event)
	if err != nil {
		return err
	}
	if !isObject(raw) {
		return errEventNotObject
	}
	b, err := frame(eventFrame{V: ProtocolVersion, ID: s.id, Event: raw})
	if err != nil {
		return err
	}
	if len(b) > s.limit {
		return errEventTooLarge
	}
	return s.c.write(b)
}

func (s *Stream) isOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state == streamOpen
}

// abandon answers e when the stream did not open in time; it reports whether it did (false: the
// stream opened meanwhile).
func (s *Stream) abandon(e *Error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != streamNew {
		return s.state != streamOpen
	}
	s.state = streamAbandoned
	_ = s.c.writeAnswer(s.id, nil, e, DefaultMaxFrame)
	return true
}
