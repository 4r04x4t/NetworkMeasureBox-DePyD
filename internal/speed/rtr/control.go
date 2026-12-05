//go:build !router

package rtr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/plainhttp"
)

// The control API (brief M-08 4.6): three POSTs on RTR's control server, each on its own
// verified TLS connection made through the run's bound dialer, answers at most 256 KiB, decoded
// into fixed structs.
const (
	controlPath     = "/RMBTControlServer/"
	maxControlBody  = 256 << 10
	controlTimeout  = 15 * time.Second
	refusedText     = "Test rejected." // RTR's ERROR_REQUEST_REJECTED (brief 4.8)
	maxErrorEntries = 10
	maxErrorLen     = 512
)

// controlError is a failed control call with its reason code and, for a refusal, the HTTP
// status and Retry-After (brief 4.8, D2, D13).
type controlError struct {
	reason     speed.Reason
	status     int
	retryAfter int64 // seconds; -1 when none or not a number of seconds
	text       string
	err        error
}

func (e *controlError) Error() string {
	if e.err != nil {
		return string(e.reason) + ": " + e.err.Error()
	}
	return string(e.reason)
}

func (e *controlError) Unwrap() error { return e.err }

func ctlFail(r speed.Reason, err error) *controlError {
	return &controlError{reason: r, retryAfter: -1, err: err}
}

// controlConn is the state of the control calls of one run.
type controlConn struct {
	r      *run
	svc    Service
	family int // the address family of the first control connection (4 or 6), 0 before it
}

// post sends body to path and decodes the answer into out; it returns the answer's error[]
// entries (bounded). HTTP 429 and 403 are a refusal; any other status than 200 is
// rtr_control_http; a body that is not one JSON object is rtr_control_error.
func (c *controlConn) post(ctx context.Context, path string, body, out any) ([]string, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, ctlFail(ReasonControlError, err)
	}
	cctx, cancel := c.r.req.Clock.WithTimeout(ctx, controlTimeout)
	defer cancel()
	conn, err := c.dial(cctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(cctx, func() { _ = conn.Close() })
	defer stop()
	if err := c.send(conn, path, payload); err != nil {
		return nil, ctlFail(ReasonControlUnreachable, err)
	}
	raw, err := c.receive(conn)
	if err != nil {
		return nil, err
	}
	var env struct {
		Error []string `json:"error"`
	}
	if err := decodeObject(raw, &env); err != nil {
		return nil, ctlFail(ReasonControlError, err)
	}
	if err := decodeObject(raw, out); err != nil {
		return nil, ctlFail(ReasonControlError, err)
	}
	return boundErrors(env.Error), nil
}

// dial opens a verified TLS connection to the service through the bound dialer.
func (c *controlConn) dial(ctx context.Context) (net.Conn, error) {
	raw, err := c.r.dialCounted(ctx, c.svc.HostPort)
	if err != nil {
		return nil, ctlFail(ReasonControlUnreachable, err)
	}
	if c.family == 0 {
		c.family = familyOf(raw.RemoteAddr())
	}
	tc, err := c.r.e.handshake(ctx, raw, c.svc.Host)
	if err != nil {
		_ = raw.Close()
		return nil, ctlFail(ReasonTLSFailed, err)
	}
	return tc, nil
}

func (c *controlConn) send(conn net.Conn, path string, payload []byte) error {
	var b bytes.Buffer
	err := plainhttp.WriteRequest(&b, plainhttp.Request{Method: "POST", Host: c.svc.Host, Target: controlPath + path,
		UserAgent: c.r.e.deps.Version, ContentLength: int64(len(payload)), ContentType: "application/json"})
	if err != nil {
		return err
	}
	b.Write(payload)
	_, err = conn.Write(b.Bytes())
	return err
}

// receive reads the answer: head, status, a body of at most maxControlBody.
func (c *controlConn) receive(conn net.Conn) ([]byte, error) {
	br := bufio.NewReaderSize(conn, plainhttp.ReaderSize)
	h, err := plainhttp.ReadHead(br, plainhttp.DefaultLimits())
	if err != nil {
		return nil, ctlFail(ReasonControlUnreachable, err)
	}
	if h.Status == 429 || h.Status == 403 {
		return nil, &controlError{reason: ReasonRefused, status: h.Status, retryAfter: h.RetryAfter}
	}
	if h.Status != 200 {
		return nil, &controlError{reason: ReasonControlHTTP, status: h.Status, retryAfter: -1}
	}
	body, err := io.ReadAll(io.LimitReader(plainhttp.NewBody(br, h, plainhttp.DefaultLimits()), maxControlBody+1))
	if err != nil {
		return nil, ctlFail(ReasonControlUnreachable, err)
	}
	if len(body) > maxControlBody {
		return nil, ctlFail(ReasonControlError, errors.New("answer too large"))
	}
	return body, nil
}

// decodeObject decodes one JSON object (nothing after it); unknown fields are ignored.
func decodeObject(raw []byte, out any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return errors.New("not a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(out); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("data after the JSON object")
	}
	return nil
}

// boundErrors keeps at most 10 entries of at most 512 bytes, printable only.
func boundErrors(in []string) []string {
	var out []string
	for _, s := range in {
		if len(out) == maxErrorEntries {
			break
		}
		if len(s) > maxErrorLen {
			s = s[:maxErrorLen]
		}
		out = append(out, printableOnly(s))
	}
	return out
}

func printableOnly(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c < ' ' || c >= 0x7f {
			b[i] = '?'
		}
	}
	return string(b)
}

// errorsReason is the reason of a non-empty error[]: RTR's refusal text pauses (D2), any other
// text is rtr_control_error without a pause (KF-0226).
func errorsReason(errs []string) *controlError {
	if len(errs) == 0 {
		return nil
	}
	for _, s := range errs {
		if s == refusedText {
			return &controlError{reason: ReasonRefused, retryAfter: -1, text: s}
		}
	}
	return &controlError{reason: ReasonControlError, retryAfter: -1, text: errs[0]}
}

func familyOf(a net.Addr) int {
	if ta, ok := a.(*net.TCPAddr); ok && ta.IP.To4() == nil {
		return 6
	}
	return 4
}

// flexInt is a number CTL sends as a JSON number or as a string of digits; bad marks a value
// that is neither (checked by the caller as a bad parameter, not a broken answer).
type flexInt struct {
	v   int64
	set bool
	bad bool
}

// UnmarshalJSON accepts an integer number or a string of at most 19 characters of an integer.
func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := string(b)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	if s == "null" {
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if len(s) == 0 || len(s) > 19 || err != nil {
		f.bad = true
		return nil
	}
	f.v, f.set = v, true
	return nil
}

// flexBool is a boolean CTL may send as "true"/"false".
type flexBool struct {
	v   bool
	set bool
}

// UnmarshalJSON accepts true, false, "true" and "false".
func (f *flexBool) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case "true", `"true"`:
		f.v, f.set = true, true
	case "false", `"false"`:
		f.v, f.set = false, true
	case "null":
	default:
		return errors.New("boolean expected")
	}
	return nil
}
