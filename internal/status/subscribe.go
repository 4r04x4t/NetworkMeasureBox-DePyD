package status

import (
	"sync"
	"sync/atomic"
)

// maxSubscribers bounds the subscriptions of one publisher (the stream cap of IPC bounds the
// watchers per uid; this bounds them all).
const maxSubscribers = 64

// Subscription receives encoded records.
type Subscription struct {
	ch      chan []byte
	dropped atomic.Int64
	owner   *subscribers
	once    sync.Once
}

// C delivers the records; it is closed by Close.
func (s *Subscription) C() <-chan []byte { return s.ch }

// Dropped is the number of records this subscription lost because it did not read in time.
func (s *Subscription) Dropped() int64 { return s.dropped.Load() }

// Close ends the subscription.
func (s *Subscription) Close() {
	s.once.Do(func() { s.owner.remove(s) })
}

type subscribers struct {
	mu   sync.Mutex
	list []*Subscription
}

// add returns a subscription; past maxSubscribers it is closed at once (its channel is closed).
func (ss *subscribers) add(buf int) *Subscription {
	if buf < 1 {
		buf = 1
	}
	s := &Subscription{ch: make(chan []byte, buf), owner: ss}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if len(ss.list) >= maxSubscribers {
		close(s.ch)
		s.once.Do(func() {})
		return s
	}
	ss.list = append(ss.list, s)
	return s
}

func (ss *subscribers) remove(s *Subscription) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for i, x := range ss.list {
		if x == s {
			ss.list = append(ss.list[:i], ss.list[i+1:]...)
			close(s.ch)
			return
		}
	}
}

// empty reports whether no subscription is open (then nothing needs encoding).
func (ss *subscribers) empty() bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return len(ss.list) == 0
}

// send offers b to every subscription without waiting.
func (ss *subscribers) send(b []byte) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for _, s := range ss.list {
		select {
		case s.ch <- b:
		default:
			s.dropped.Add(1)
		}
	}
}
