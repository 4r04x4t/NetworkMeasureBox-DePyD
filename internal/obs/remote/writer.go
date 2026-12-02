package remote

import (
	"context"
	"errors"
	"time"
)

// run is the sink's writer: it connects with backoff, serves the audit queue before the log
// queue, and reconnects after a failure.
func (s *Sink) run() {
	defer close(s.done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-s.quit
		cancel()
	}()
	backoff := backoffMin
	for !s.stop.Load() {
		c, err := dial(ctx, s.o.Clock, s.o.Dialer, s.o.Target, s.o.RootCAs)
		if err != nil {
			s.setState(StateConnecting)
			if errors.Is(err, errTLSVerify) {
				s.setState(StateTLSVerifyFailed)
			}
			s.failed(err)
			if !s.sleep(backoff) {
				return
			}
			backoff = min(2*backoff, backoffMax)
			continue
		}
		backoff = backoffMin
		s.connected(c)
		c.watch(s.poke)
		err = s.serve(c)
		c.close()
		s.disconnected()
		if err != nil && !s.stop.Load() {
			s.failed(err)
		}
	}
}

func (s *Sink) setState(st string) {
	s.mu.Lock()
	s.state = st
	s.mu.Unlock()
}

// sleep waits d on the Clock, or until the sink stops (false).
func (s *Sink) sleep(d time.Duration) bool {
	t := s.o.Clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C():
		return true
	case <-s.quit:
		return false
	}
}

func (s *Sink) connected(c *conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conn, s.state = c, StateUp
}

// disconnected starts the resend at the oldest unconfirmed audit record (at least once delivery).
func (s *Sink) disconnected() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conn = nil
	if s.state == StateUp {
		s.state = StateConnecting
	}
	for i := range s.audit.items {
		s.audit.items[i].written = false
	}
}

// next picks the next frame: the oldest audit record not yet written on this connection, else
// the oldest log line. wait reports audit records that wait for their acknowledgement.
func (s *Sink) next() (frame []byte, audit int, wait bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, it := range s.audit.items {
		if !it.written {
			return it.frame, i, false
		}
	}
	if it, ok := s.logQ.pop(); ok {
		return it.frame, -1, false
	}
	return nil, -1, len(s.audit.items) > 0
}

// serve writes until the connection fails or the sink stops. Acknowledgements are also polled
// between writes, so a continuous log stream never holds back an audit confirmation.
func (s *Sink) serve(c *conn) error {
	lastPoll := s.o.Clock.Mono()
	for !s.stop.Load() {
		if c.broken.Load() {
			return errBroken
		}
		frame, ai, wait := s.next()
		if frame == nil {
			if err := s.idle(c, wait); err != nil {
				return err
			}
			lastPoll = s.o.Clock.Mono()
			continue
		}
		if err := c.write(s.o.Clock, frame, s.o.writeTimeout); err != nil {
			return err
		}
		s.afterWrite(c, ai)
		if now := s.o.Clock.Mono(); s.o.Confirm == ConfirmAcked && now.Sub(lastPoll) >= ackPoll {
			s.pollAcks(c)
			lastPoll = now
		}
	}
	return nil
}

// idle waits for new work, polling the acknowledgements while audit records wait for them.
func (s *Sink) idle(c *conn, wait bool) error {
	if !wait || s.o.Confirm != ConfirmAcked {
		select {
		case <-s.wake:
		case <-s.quit:
		}
		return nil
	}
	t := s.o.Clock.NewTimer(ackPoll)
	defer t.Stop()
	select {
	case <-s.wake:
	case <-s.quit:
	case <-t.C():
		s.pollAcks(c)
	}
	return nil
}

// afterWrite records a completed write: the log path's delivery time, or an audit record's
// written state and end offset; under ConfirmWritten the record is confirmed now.
func (s *Sink) afterWrite(c *conn, ai int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ai < 0 {
		s.logLast, s.hasLog = s.o.Clock.Wall().UnixMilli(), true
		return
	}
	it := &s.audit.items[ai]
	it.written, it.end = true, c.written()
	s.written, s.hasWrit = it.seq, true
	if s.o.Confirm == ConfirmWritten {
		s.confirmHeadLocked()
	}
}

// pollAcks confirms the head records whose frame the peer acknowledged: written − SIOCOUTQ ≥ end.
// Where the ioctl fails only written is known and nothing is confirmed this way.
func (s *Sink) pollAcks(c *conn) {
	q, err := s.o.outq(c)
	if err != nil {
		return
	}
	acked := c.written() - q
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.audit.items) > 0 && s.audit.items[0].written && s.audit.items[0].end <= acked {
		s.confirmHeadLocked()
	}
}

// confirmHeadLocked removes the oldest record as delivered and wakes WaitDelivered.
func (s *Sink) confirmHeadLocked() {
	it := s.audit.items[0]
	s.audit.items[0] = auditItem{}
	s.audit.items = s.audit.items[1:]
	s.audit.bytes -= len(it.frame)
	if len(s.audit.items) == 0 {
		s.audit.final = false
	}
	bs, _ := s.o.Clock.Boot()
	s.delivered = delivery{seq: it.seq, at: bs, ts: s.o.Clock.Wall().UnixMilli(), ok: true}
	close(s.confirmed)
	s.confirmed = make(chan struct{})
}
