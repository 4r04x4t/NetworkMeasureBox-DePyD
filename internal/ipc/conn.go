package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"

	"nmb/internal/statefile/strictjson"
)

// conn is one accepted connection: one request at a time, then possibly one stream.
type conn struct {
	s     *Server
	uc    *net.UnixConn
	peer  Peer
	limit int

	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
	wmu    sync.Mutex // one frame written at a time

	mu        sync.Mutex
	held      bool // a holds_connection verb answered: no idle rule
	streaming bool
}

func newConn(s *Server, uc *net.UnixConn, peer Peer, limit int) *conn {
	ctx, cancel := context.WithCancel(context.Background())
	return &conn{s: s, uc: uc, peer: peer, limit: limit, ctx: ctx, cancel: cancel}
}

func (c *conn) close() {
	c.once.Do(func() {
		c.cancel()
		_ = c.uc.Close()
	})
}

// refuseBusy is a connection over a cap: accepted, answered busy, closed (brief 3.11.3, so the
// client sees a reason).
func (c *conn) refuseBusy() {
	_ = c.writeAnswer(0, nil, NewError(CodeBusy, "too many connections"), DefaultMaxFrame)
	c.close()
}

// serve reads frames until the connection ends: closed by the client, by the idle rule, by a
// frame over the read limit, by a frame sent during a stream, or by the server. Its frame reader
// is the server's to reuse once serve has returned (RT-1043b6): nothing reads it after that, and
// a request's args are a copy, never a slice of the reader's buffer.
func (c *conn) serve() {
	defer c.close()
	fr := c.s.readers.get(c.uc)
	defer c.s.readers.put(fr)
	for {
		stop := c.armIdle()
		line, err := fr.next(c.limit)
		stop()
		if errors.Is(err, errTooLong) {
			c.s.notice(Notice{Event: "ipc_frame_refused", UID: c.peer.UID, Code: CodeInvalid})
			_ = c.writeAnswer(0, nil, NewError(CodeInvalid, "frame over the read limit").WithReason(ReasonFrameLimit), DefaultMaxFrame)
			return
		}
		if err != nil || c.isStreaming() || !c.serveFrame(line) {
			return
		}
	}
}

// armIdle closes the connection after IdleTimeout without a frame, unless a stream is open or a
// holds_connection verb holds it.
func (c *conn) armIdle() func() {
	c.mu.Lock()
	exempt := c.held || c.streaming
	c.mu.Unlock()
	if exempt {
		return func() {}
	}
	stop := c.s.cfg.Clock.AfterFunc(IdleTimeout, func() {
		c.s.notice(Notice{Event: "ipc_idle_closed", UID: c.peer.UID})
		c.close()
	})
	return func() { stop() }
}

func (c *conn) isStreaming() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.streaming
}

func (c *conn) setHeld() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = true
}

func (c *conn) setStreaming() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.streaming = true
}

// write sends one frame. A client that does not take it within StreamWriteTimeout is dropped
// (F-04c 3.10.1: "the server drops a client that does not read for 5 s").
func (c *conn) write(b []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.ctx.Err() != nil {
		return net.ErrClosed
	}
	stop := c.s.cfg.Clock.AfterFunc(StreamWriteTimeout, func() {
		c.s.notice(Notice{Event: "ipc_stream_dropped", UID: c.peer.UID})
		c.close()
	})
	_, err := c.uc.Write(b)
	stop()
	return err
}

// writeAnswer sends the answer to id: the result, or the error body when e is set. An answer
// over limit is replaced by internal.
func (c *conn) writeAnswer(id int64, result json.RawMessage, e *Error, limit int) error {
	a := answerFrame{V: ProtocolVersion, ID: id, OK: e == nil, Result: result, Error: e}
	b, err := frame(a)
	if err == nil && len(b) > limit {
		err = errors.New("answer over the frame limit")
	}
	if err != nil {
		a = answerFrame{V: ProtocolVersion, ID: id, Error: NewError(CodeInternal, "the answer could not be sent within the frame limit")}
		if b, err = frame(a); err != nil {
			return err
		}
	}
	return c.write(b)
}

// answer sends a handler's outcome.
func (c *conn) answer(id int64, res any, herr error, limit int) bool {
	if herr != nil {
		return c.writeAnswer(id, nil, asError(herr), DefaultMaxFrame) == nil
	}
	raw, err := rawResult(res)
	if err != nil || !isObject(raw) {
		return c.writeAnswer(id, nil, NewError(CodeInternal, "the result is not an object"), DefaultMaxFrame) == nil
	}
	return c.writeAnswer(id, raw, nil, limit) == nil
}

// asError keeps an *Error (with its key made right) and hides every other error's text.
func asError(err error) *Error {
	var e *Error
	if errors.As(err, &e) && e != nil {
		out := NewError(e.Code, e.Detail)
		out.Params, out.Issues = e.Params, e.Issues
		return out
	}
	return NewError(CodeInternal, "internal error")
}

// decodeArgs decodes args strictly: members by their exact names, unknown members refused.
func decodeArgs(args json.RawMessage, v any) error {
	return strictjson.Decode(args, v, strictjson.RefuseUnknown)
}
