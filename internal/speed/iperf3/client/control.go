package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/proto"
)

// message is one state byte of the control connection, with the report of a SERVER_ERROR.
type message struct {
	state  proto.State
	report *proto.ServerErrorReport
	err    error
}

// readMessage reads one state byte and, after SERVER_ERROR, its report.
func readMessage(r io.Reader) (message, error) {
	st, err := proto.ReadState(r)
	if err != nil {
		return message{state: st}, err
	}
	m := message{state: st}
	if st == proto.ServerError {
		rep, err := proto.ReadServerError(r)
		if err != nil {
			return m, err
		}
		m.report = &rep
	}
	return m, nil
}

// readFailure classifies an error reading the control connection: an unknown state byte is a
// protocol error, anything else (a close, a reset) the closed control connection.
func (s *session) readFailure(err error) error {
	if errors.Is(err, proto.ErrProtocol) {
		return &Failure{Reason: speed.ReasonProtocolError, Phase: s.phase, Err: err}
	}
	return &Failure{Reason: speed.ReasonControlClosed, Phase: s.phase, Err: err}
}

// check compares a message with the state the protocol expects now (brief M-09 3.6): busy is
// ACCESS_DENIED before the parameters, a refusal a SERVER_ERROR with a policy number.
func (s *session) check(m message, want proto.State) error {
	if m.state == want {
		return nil
	}
	switch m.state {
	case proto.AccessDenied:
		if s.phase == PhaseCookie {
			return &Failure{Reason: speed.ReasonServerBusy, Phase: s.phase}
		}
		return &Failure{Reason: speed.ReasonServerError, Phase: s.phase, Err: errors.New("ACCESS_DENIED after the cookie")}
	case proto.ServerError:
		reason := speed.ReasonServerError
		if m.report != nil && proto.IsPolicyRefusal(m.report.Number) {
			reason = speed.ReasonServerRefused
		}
		return &Failure{Reason: reason, Phase: s.phase, Server: m.report}
	case proto.ServerTerminate:
		return &Failure{Reason: speed.ReasonServerTerminated, Phase: s.phase}
	}
	return &Failure{Reason: speed.ReasonProtocolError, Phase: s.phase,
		Err: fmt.Errorf("%v while %v was expected", m.state, want)}
}

// runTest is the running phase: the streams move data for the planned time on the client's own
// timer, while one reader watches the control connection for an early SERVER_ERROR,
// SERVER_TERMINATE or close. It returns that reader's channel, which delivers the next message.
func (s *session) runTest(ctx context.Context, m *Measurement) (<-chan message, error) {
	s.phase = PhaseRunning
	if sts := s.snapshot(); len(sts) > 0 {
		m.Congestion = congestionName(sts[0].conn)
	}
	start := s.clk.Mono()
	sleepCtx, wake := context.WithCancel(ctx)
	defer wake()
	msgs := make(chan message, 1)
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		msg, err := readMessage(s.ctrl)
		msg.err = err
		msgs <- msg
		wake()
	}()
	s.startStreams(ctx)
	samples := s.startSampler(sleepCtx)
	err := s.clk.Sleep(sleepCtx, s.cfg.Duration)
	s.stopSenders()
	end := s.clk.Mono()
	m.Local1s = samples.finish(s)
	if s.cfg.Reverse {
		m.Recv = s.recvWindow()
	}
	if err != nil {
		return nil, s.earlyEnd(ctx, msgs)
	}
	if bad := s.streamFailed(); bad != nil {
		return nil, &Failure{Reason: speed.ReasonStreamFailed, Phase: s.phase, Err: bad}
	}
	m.Window, m.WindowRecv = end.Sub(start), s.received()
	if err := proto.WriteState(s.ctrl, proto.TestEnd); err != nil {
		return nil, s.readFailure(err)
	}
	return msgs, nil
}

// earlyEnd explains a running phase that ended before its time: the context, or a message (or a
// close) of the server.
// Every state byte here is out of phase, TEST_END included (only the client sends it): a
// stated error is classified, anything else is a protocol error. It never returns nil.
func (s *session) earlyEnd(ctx context.Context, msgs <-chan message) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var msg message
	select {
	case msg = <-msgs:
	case <-ctx.Done():
		return ctx.Err()
	}
	if msg.err != nil {
		return s.readFailure(msg.err)
	}
	if err := s.check(msg, noState); err != nil {
		return err
	}
	return &Failure{Reason: speed.ReasonProtocolError, Phase: s.phase, Err: errors.New("a state byte during the running phase")}
}

// noState is a state no message can match: every message checked against it is out of phase.
const noState proto.State = 0

// exchangeResults waits for EXCHANGE_RESULTS, sends this side's results and reads the server's.
func (s *session) exchangeResults(ctx context.Context, msgs <-chan message, m *Measurement) error {
	s.phase = PhaseResults
	if msgs == nil {
		return &Failure{Reason: speed.ReasonProtocolError, Phase: s.phase, Err: errors.New("no control reader")}
	}
	err := s.guard(ctx, func(pctx context.Context) error {
		var msg message
		select {
		case msg = <-msgs:
		case <-pctx.Done():
			return pctx.Err()
		}
		if msg.err != nil {
			return s.readFailure(msg.err)
		}
		return s.check(msg, proto.ExchangeResults)
	})
	if err != nil {
		return err
	}
	own, err := proto.EncodeResults(s.ownResults(m))
	if err != nil {
		return &Failure{Reason: speed.ReasonProtocolError, Phase: s.phase, Err: err}
	}
	return s.guard(ctx, func(context.Context) error {
		if err := proto.WriteFrame(s.ctrl, own); err != nil {
			return s.readFailure(err)
		}
		body, err := proto.ReadFrame(s.ctrl, s.cfg.MaxResults)
		if err != nil {
			return s.readFailure(err)
		}
		r, err := proto.DecodeResults(body, proto.StreamIDs(s.cfg.Streams))
		if err != nil {
			return &Failure{Reason: speed.ReasonProtocolError, Phase: s.phase, Err: err}
		}
		m.Server = r
		return nil
	})
}

// finish waits for DISPLAY_RESULTS and answers IPERF_DONE.
func (s *session) finish(ctx context.Context) error {
	s.phase = PhaseEnd
	// doneSent: IPERF_DONE is written, the test is complete. A cancel that lands after the write
	// and before the guard's own stop must not turn it into a cancelled run (gate INT-2c,
	// TestCancelDuringDrainKeepsTheValue): the guard then says ctx.Err() although fn succeeded.
	doneSent := false
	err := s.guard(ctx, func(context.Context) error {
		if err := s.expect(proto.DisplayResults); err != nil {
			return err
		}
		if err := proto.WriteState(s.ctrl, proto.IperfDone); err != nil {
			return err
		}
		doneSent = true
		return nil
	})
	if doneSent {
		s.drain(ctx)
		return nil
	}
	return err
}

// drain lets a download's streams read what is still in flight until the server closes them
// (after IPERF_DONE), at most PhaseWait, so that the data use counts every byte that came
// (decision N-2 of round 3). A server that keeps them open is not a failure: the streams are
// closed when the wait ends. A cancel during the drain ends it too and keeps the measurement:
// the test was complete at IPERF_DONE (orchestrator, round 4).
func (s *session) drain(ctx context.Context) {
	if !s.cfg.Reverse {
		return
	}
	dctx, cancel := s.clk.WithTimeout(ctx, PhaseWait)
	defer cancel()
	done := make(chan struct{})
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		s.receivers.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-dctx.Done():
	}
}

// ownResults is this side's result object: per stream the bytes it sent (upload) or received
// (download), its retransmits when it sent and TCP_INFO was read, else -1. The CPU members are
// required by the server; the client sends 0, it does not measure them per test.
func (s *session) ownResults(m *Measurement) proto.Results {
	r := proto.Results{SenderHasRetransmits: -1}
	if !s.cfg.Reverse {
		r.SenderHasRetransmits = 0
		if m.Local1s.Known {
			r.SenderHasRetransmits = 1
		}
	}
	ids := proto.StreamIDs(s.cfg.Streams)
	secs := float64(m.Window) / float64(time.Second)
	for i, st := range s.snapshot() {
		sr := proto.StreamResult{ID: ids[i], Bytes: st.bytes.Load(), Retransmits: -1, EndTime: secs, HasTimes: true}
		if st.sender && m.Local1s.Known {
			sr.Retransmits = int64(st.retrans.Load()) // #nosec G115 -- a 32-bit kernel counter
		}
		r.Streams = append(r.Streams, sr)
	}
	return r
}
