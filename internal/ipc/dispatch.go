package ipc

import (
	"errors"
)

// serveFrame answers one request frame; false ends the connection.
func (c *conn) serveFrame(line []byte) bool {
	req, e := decodeRequest(line)
	if e != nil {
		c.s.notice(Notice{Event: "ipc_frame_refused", UID: c.peer.UID, Code: e.Code})
		return c.writeAnswer(req.ID, nil, e, DefaultMaxFrame) == nil
	}
	v, e := c.check(req, len(line))
	if e != nil {
		c.s.notice(Notice{Event: "ipc_refused", UID: c.peer.UID, Verb: knownVerb(c.s, req.Verb), Code: e.Code})
		return c.writeAnswer(req.ID, nil, e, DefaultMaxFrame) == nil
	}
	r := &Request{ID: req.ID, Verb: req.Verb, Args: req.Args, Peer: c.peer}
	if v.Stream {
		return c.startStream(v, r)
	}
	return c.call(v, r)
}

// knownVerb names the verb in a notice only when it is in the table (an unknown name is the
// peer's text and stays out of the log).
func knownVerb(s *Server, name string) string {
	if _, ok := s.verbs[name]; ok {
		return name
	}
	return ""
}

// check is the order of refusals: an unknown verb, a peer that may not call it, a frame over the
// verb's own limit (O-F04-365), a source that is not the peer's own (O-F04-653).
func (c *conn) check(req requestFrame, size int) (*Verb, *Error) {
	v, ok := c.s.verbs[req.Verb]
	switch {
	case !ok:
		return nil, NewError(CodeUnknownVerb, "no such verb")
	case !v.Callers.permits(c.peer.Components, c.s.cfg.Self):
		return nil, NewError(CodeRefused, "the peer may not call this verb").WithReason(ReasonNotCaller)
	case size > v.maxFrame():
		return nil, NewError(CodeInvalid, "frame over the verb's limit").WithReason(ReasonFrameLimit)
	case v.Callers.OwnSource && !ownSource(req.Args, c.peer.Components):
		return nil, NewError(CodeRefused, "source is not a component of the peer").WithReason(ReasonNotOwnSource)
	}
	return v, nil
}

type outcome struct {
	res any
	err error
}

// call runs the handler with the verb's answer limit (O-F04-654). A handler past its limit is
// answered timeout and the connection is closed, so that one request at a time stays true; the
// connection's place stays taken until the handler has ended, so a handler that ignores its ctx
// holds one place of its peer's uid and never more than the caps allow (the place, not the
// handler, is what a peer could otherwise pile up). A handler that fails because its ctx ended
// at the limit is the same timeout, whichever of the two the select sees first.
func (c *conn) call(v *Verb, r *Request) bool {
	ctx, cancel := c.s.cfg.Clock.WithTimeout(c.ctx, v.answerTimeout())
	defer cancel()
	done := make(chan outcome, 1)
	c.s.wg.Add(1) // from the connection's own goroutine, which wg counts already
	go func() {
		defer c.s.wg.Done()
		res, err := v.Handle(ctx, r)
		done <- outcome{res, err}
	}()
	select {
	case o := <-done:
		if o.err != nil && ctx.Err() != nil {
			c.timedOut(v, r)
			return false
		}
		ok := c.answer(r.ID, o.res, o.err, v.maxFrame())
		if ok && o.err == nil && v.HoldsConnection {
			c.setHeld()
		}
		return ok
	case <-ctx.Done():
		c.timedOut(v, r)
		<-done
		return false
	}
}

// timedOut answers timeout, unless the connection ended already, and closes the connection.
func (c *conn) timedOut(v *Verb, r *Request) {
	if c.ctx.Err() == nil {
		c.s.notice(Notice{Event: "ipc_answer_timeout", UID: c.peer.UID, Verb: v.Name, Code: CodeTimeout})
		_ = c.writeAnswer(r.ID, nil, NewError(CodeTimeout, "no answer within the verb's limit"), DefaultMaxFrame)
	}
	c.close()
}

// startStream opens a stream: the per-uid cap, then the handler, which must Open within the
// verb's answer limit. A handler that returns before Open is answered with its error and the
// connection goes on.
func (c *conn) startStream(v *Verb, r *Request) bool {
	if !c.s.openStream(c.peer.UID) {
		c.s.notice(Notice{Event: "ipc_busy", UID: c.peer.UID, Verb: v.Name, Code: CodeBusy})
		return c.writeAnswer(r.ID, nil, NewError(CodeBusy, "too many open streams"), DefaultMaxFrame) == nil
	}
	st := newStream(c, r.ID, v.maxFrame())
	ended := make(chan error, 1)
	c.s.wg.Add(1) // from the connection's own goroutine, which wg counts already
	go func() {
		defer c.s.wg.Done()
		ended <- v.HandleStream(c.ctx, r, st)
	}()
	timer := c.s.cfg.Clock.NewTimer(v.answerTimeout())
	defer timer.Stop()
	select {
	case <-st.opened:
		c.setStreaming()
		c.goFinish(ended)
		return true
	case err := <-ended:
		if st.isOpen() {
			c.finishEnded()
			return false
		}
		c.s.closeStream(c.peer.UID)
		if err == nil {
			err = errors.New("the stream ended before it opened")
		}
		return c.answer(r.ID, nil, err, DefaultMaxFrame)
	case <-timer.C():
		if !st.abandon(NewError(CodeTimeout, "the stream did not open within the verb's limit")) {
			c.setStreaming() // it opened just now
			c.goFinish(ended)
			return true
		}
		c.s.notice(Notice{Event: "ipc_answer_timeout", UID: c.peer.UID, Verb: v.Name, Code: CodeTimeout})
		c.goFinish(ended)
		return false
	}
}

// goFinish waits, on a goroutine wg counts, for the stream's handler, then frees its place and
// ends the connection (a stream lasts until the client closes; F-04c 3.10.1).
func (c *conn) goFinish(ended <-chan error) {
	c.s.wg.Add(1) // from the connection's own goroutine, which wg counts already
	go func() {
		defer c.s.wg.Done()
		<-ended
		c.finishEnded()
	}()
}

func (c *conn) finishEnded() {
	c.s.closeStream(c.peer.UID)
	c.close()
}
