package ipc

import (
	"context"
)

// Events is the client side of a stream: the connection carries nothing else from then on.
type Events struct {
	cl    *Client
	id    int64
	limit int
}

// Stream opens a stream verb (status.watch, log.follow): the answer within the verb's answer
// limit, its result into result, then events through Next until Close.
func (cl *Client) Stream(ctx context.Context, verb string, args any, result any) (*Events, error) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	spec := cl.spec(verb)
	if !spec.Stream {
		return nil, NewError(CodeInvalid, "not a stream verb")
	}
	raw, err := cl.exchange(ctx, verb, args, spec)
	if err != nil {
		return nil, err
	}
	if err := decodeResult(raw, result); err != nil {
		return nil, err
	}
	cl.streaming = true
	return &Events{cl: cl, id: cl.next, limit: spec.maxFrame()}, nil
}

// Next waits for the next event and decodes it into v. It waits until ctx ends (which closes
// the connection) or the server ends the stream.
func (ev *Events) Next(ctx context.Context, v any) error {
	stop := context.AfterFunc(ctx, func() { _ = ev.cl.uc.Close() })
	defer stop()
	line, err := ev.cl.fr.next(ev.limit)
	if err != nil {
		return NewError(CodeUnavailable, "the stream ended")
	}
	raw, err := decodeEvent(line, ev.id)
	if err != nil {
		_ = ev.cl.uc.Close()
		return NewError(CodeInternal, "the server's event breaks the protocol")
	}
	return decodeResult(raw, v)
}

// Close ends the stream by closing the connection.
func (ev *Events) Close() error { return ev.cl.Close() }
