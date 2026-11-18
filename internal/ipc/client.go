package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"

	"nmb/internal/clock"
	"nmb/internal/statefile"
	"nmb/internal/statefile/strictjson"
)

// Target is the server a client connects to (brief 3.11.3, O-F04-425; F-04d 4.9.2). The socket's
// owner and the serving process's user are two checks of two things: a component's own socket
// (ipc.Listen) is owned by the component's user, who also serves it (ComponentTarget), but the
// bridge writer's RUN/db-bridge/ctl.sock is made by the init system, owned by root, and served
// by the bridge writer's user after socket activation (F-04c 3.9.3, F-04d 4.9.2; review round 2).
type Target struct {
	Dir   *statefile.Dir // the serving component's RUN folder, opened through the checked RUN root
	Name  string         // SocketName
	Owner uint32         // the socket's owner, checked by lstat through Dir before connect: the serving user, or 0 for a socket the init system made
	UID   uint32         // the serving process's user, checked by SO_PEERCRED after connect: System.LookupUser of P-10's name, 0 for the root component, the bridge writer's user for RUN/db-bridge/ctl.sock

	dial func() (*net.UnixConn, error) // tests only: replaces the pre-checked dial
}

// ComponentTarget is the target of a component's own socket RUN/<comp>/ctl.sock: made by the
// component (ipc.Listen), so owned and served by its user uid.
func ComponentTarget(dir *statefile.Dir, uid uint32) Target {
	return Target{Dir: dir, Name: SocketName, Owner: uid, UID: uid}
}

// Client is one connection to a component's socket: one request at a time, or one stream.
type Client struct {
	clk   clock.Clock
	uc    *net.UnixConn
	fr    *frameReader
	specs map[string]Spec

	mu        sync.Mutex
	next      int64
	broken    bool
	streaming bool
}

// Dial connects to the target: the socket is checked through the folder handle (a socket, not a
// link, owned by the target's Owner), connected by its name through that handle (no path, no
// sun_path limit), and then, before anything is sent, the peer's credentials are read with
// SO_PEERCRED: a uid other than the target's UID is refused with reason peer_mismatch (this
// closes the window between the check and the connect). specs gives the verbs' frame and answer
// limits; a verb not in it has the defaults.
func Dial(ctx context.Context, clk clock.Clock, t Target, specs []Spec) (*Client, error) {
	ctx, cancel := clk.WithTimeout(ctx, ConnectTimeout)
	defer cancel()
	uc, err := t.connect()
	if err != nil {
		return nil, dialError(err)
	}
	if ctx.Err() != nil {
		_ = uc.Close()
		return nil, NewError(CodeUnavailable, "no connection within the connect limit")
	}
	cred, err := Credentials(uc)
	if err != nil || cred.Uid != t.UID {
		_ = uc.Close()
		return nil, NewError(CodeRefused, "the server is not the expected user").WithReason(ReasonPeerMismatch)
	}
	m := map[string]Spec{}
	for _, s := range specs {
		m[s.Name] = s
	}
	return &Client{clk: clk, uc: uc, fr: newFrameReader(uc), specs: m}, nil
}

func (t Target) connect() (*net.UnixConn, error) {
	if t.dial != nil {
		return t.dial()
	}
	if t.Dir == nil {
		return nil, errors.New("ipc: a target needs its folder")
	}
	return t.Dir.DialUnix(t.Name, t.Owner)
}

// dialError maps a refusal of the socket check or the connect.
func dialError(err error) *Error {
	switch statefile.ReasonOf(err) {
	case statefile.ReasonWrongOwner, statefile.ReasonNotRegular:
		return NewError(CodeRefused, "the socket is not the expected user's socket").WithReason(ReasonPeerMismatch)
	case statefile.ReasonBusy:
		return NewError(CodeBusy, "the server's queue is full")
	}
	return NewError(CodeUnavailable, "the server cannot be reached")
}

func (cl *Client) spec(verb string) Spec {
	if s, ok := cl.specs[verb]; ok {
		return s
	}
	return Spec{Name: verb}
}

// Call sends one request and waits for its answer within the verb's answer limit; no answer in
// time is unavailable (F-04c 3.10.1) and closes the connection. result, if not nil, receives the
// answer's result. An error answer is returned as *Error after its body was checked.
func (cl *Client) Call(ctx context.Context, verb string, args any, result any) error {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	spec := cl.spec(verb)
	if spec.Stream {
		return NewError(CodeInvalid, "a stream verb is opened with Stream")
	}
	raw, err := cl.exchange(ctx, verb, args, spec)
	if err != nil {
		return err
	}
	return decodeResult(raw, result)
}

// decodeResult reads an answer's result or an event into the caller's value (nil: not read):
// members by their exact names, members the caller does not know left out.
func decodeResult(raw json.RawMessage, v any) error {
	if v == nil {
		return nil
	}
	if err := strictjson.Decode(raw, v, strictjson.IgnoreUnknown); err != nil {
		return NewError(CodeInternal, "the server's value does not fit the caller's shape")
	}
	return nil
}

// exchange writes one request and reads its answer.
func (cl *Client) exchange(ctx context.Context, verb string, args any, spec Spec) (json.RawMessage, error) {
	if cl.broken || cl.streaming {
		return nil, NewError(CodeUnavailable, "the connection is not usable")
	}
	b, id, err := cl.request(verb, args, spec)
	if err != nil {
		return nil, err
	}
	ctx, cancel := cl.clk.WithTimeout(ctx, spec.answerTimeout())
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = cl.uc.Close() })
	defer stop()
	_, werr := cl.uc.Write(b)
	line, rerr := cl.fr.next(spec.maxFrame())
	if !stop() && rerr == nil {
		cl.broken = true // the limit passed as the answer came: the connection is being closed
	}
	if rerr != nil {
		cl.broken = true
		if ctx.Err() != nil {
			return nil, NewError(CodeUnavailable, "no answer within the verb's limit")
		}
		return nil, NewError(CodeUnavailable, "the connection ended")
	}
	raw, e, err := decodeAnswer(line, id)
	switch {
	case err != nil:
		cl.broken = true
		return nil, NewError(CodeInternal, "the server's answer breaks the protocol")
	case e != nil && e.Code == CodeTimeout:
		return nil, NewError(CodeUnavailable, "no answer within the verb's limit") // F-04c 3.10.1
	case e != nil:
		return nil, e
	case werr != nil:
		cl.broken = true
		return nil, NewError(CodeUnavailable, "the request could not be sent")
	}
	return raw, nil
}

// request encodes the next request; one over the verb's limit is refused here.
func (cl *Client) request(verb string, args any, spec Spec) ([]byte, int64, error) {
	if !VerbCode(verb) {
		return nil, 0, NewError(CodeInvalid, "not a verb code")
	}
	rawArgs, err := rawResult(args)
	if err != nil || !isObject(rawArgs) {
		return nil, 0, NewError(CodeInvalid, "args must be an object")
	}
	cl.next++
	b, err := frame(requestFrame{V: ProtocolVersion, ID: cl.next, Verb: verb, Args: rawArgs})
	if err != nil {
		return nil, 0, NewError(CodeInvalid, "args cannot be encoded")
	}
	if len(b) > spec.maxFrame() {
		return nil, 0, NewError(CodeInvalid, "the request is over the verb's frame limit").WithReason(ReasonFrameLimit)
	}
	return b, cl.next, nil
}

// Close closes the connection; a Call or Next in progress ends with unavailable.
func (cl *Client) Close() error { return cl.uc.Close() }
