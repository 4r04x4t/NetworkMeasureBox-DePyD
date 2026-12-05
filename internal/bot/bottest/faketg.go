package bottest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// FakeTelegram is the tests' Telegram server (brief section 7: no test talks to Telegram). It
// is no server at all: Dial hands out an in-memory connection that reads the request the
// client writes and puts the scripted answer where the client reads. Nothing is sent anywhere.
type FakeTelegram struct {
	mu sync.Mutex
	// Handler answers one request; nil: every request is answered ok.
	Handler func(Request) Reply
	// DialErr, when set, makes every Dial fail with it.
	DialErr  error
	requests []Request
	hung     chan struct{}
	dials    int
	open     int
	maxOpen  int
}

// Request is one request as the fake read it. The token is never kept: TokenOK says whether
// the path was the fake token's.
type Request struct {
	Method  string // the Bot API method of the path
	TokenOK bool
	// OtherTokenOK: the path was the second fake token's (a changed secret).
	OtherTokenOK bool
	Line         string // the request line with the token replaced by <token>
	Headers      map[string]string
	ChatID       int64
	Text         string
	Body         map[string]any
}

// Reply is the scripted answer.
type Reply struct {
	Status int    // 0: 200
	Body   string // "": {"ok":true,"result":{}}
	// Raw, when set, is written as the whole answer instead of Status and Body.
	Raw string
	// Hang: no answer at all; the client's read blocks until the connection is closed or its
	// deadline is set.
	Hang bool
	// Close: the connection ends after this answer ("Connection: close").
	Close bool
	// Chunked sends the body chunked instead of with a Content-Length.
	Chunked bool
}

// OKBody is the body of a plain ok answer.
const OKBody = `{"ok":true,"result":{}}`

// ErrorBody is Telegram's error body for a status.
func ErrorBody(code int, retryAfter int) string {
	b := `{"ok":false,"error_code":` + strconv.Itoa(code) + `,"description":"a description the bot never keeps"`
	if retryAfter > 0 {
		b += `,"parameters":{"retry_after":` + strconv.Itoa(retryAfter) + `}`
	}
	return b + "}"
}

// Dial is the connection source of the tests.
func (f *FakeTelegram) Dial(context.Context) (net.Conn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dials++
	if f.DialErr != nil {
		return nil, f.DialErr
	}
	f.open++
	f.maxOpen = max(f.maxOpen, f.open)
	return &fakeConn{srv: f, wake: make(chan struct{}, 1)}, nil
}

// Hung gets one value each time a client's read starts to wait for an answer that does not
// come (Reply.Hang): from then on the client's read bound is scheduled on its clock.
func (f *FakeTelegram) Hung() <-chan struct{} { return f.hungChan() }

func (f *FakeTelegram) hungChan() chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hung == nil {
		f.hung = make(chan struct{}, 64)
	}
	return f.hung
}

// Requests are the requests read so far.
func (f *FakeTelegram) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.requests...)
}

// Sends are the sendMessage requests read so far.
func (f *FakeTelegram) Sends() []Request {
	var out []Request
	for _, r := range f.Requests() {
		if r.Method == "sendMessage" {
			out = append(out, r)
		}
	}
	return out
}

// Counts are the dials made, the connections open now and the most that were open at once.
func (f *FakeTelegram) Counts() (dials, open, maxOpen int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dials, f.open, f.maxOpen
}

// answer notes the request and renders the reply.
func (f *FakeTelegram) answer(req Request) (raw []byte, hang, closeAfter bool) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	h := f.Handler
	f.mu.Unlock()
	var rep Reply
	if h != nil {
		rep = h(req)
	}
	switch {
	case rep.Hang:
		return nil, true, false
	case rep.Raw != "":
		return []byte(rep.Raw), false, rep.Close
	}
	if rep.Status == 0 {
		rep.Status = 200
	}
	if rep.Body == "" {
		rep.Body = OKBody
	}
	head := "HTTP/1.1 " + strconv.Itoa(rep.Status) + " Status\r\nContent-Type: application/json\r\nServer: fake\r\n"
	if rep.Close {
		head += "Connection: close\r\n"
	}
	if rep.Chunked {
		half := len(rep.Body) / 2
		return []byte(head + "Transfer-Encoding: chunked\r\n\r\n" + strconv.FormatInt(int64(half), 16) + "\r\n" + rep.Body[:half] + "\r\n" +
			strconv.FormatInt(int64(len(rep.Body)-half), 16) + ";ext=1\r\n" + rep.Body[half:] + "\r\n0\r\nTrailer: x\r\n\r\n"), false, rep.Close
	}
	return []byte(head + "Content-Length: " + strconv.Itoa(len(rep.Body)) + "\r\n\r\n" + rep.Body), false, rep.Close
}

// fakeConn is one in-memory connection.
type fakeConn struct {
	srv  *FakeTelegram
	mu   sync.Mutex
	in   []byte // written by the client, not yet a whole request
	out  []byte // the answers the client has not read
	wake chan struct{}
	// closed: by the client; ended: the server ended it after an answer; expired: a deadline
	// in the past was set.
	closed, ended, expired bool
}

var errClosed = errors.New("fake telegram: use of a closed connection")

func (c *fakeConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.closed:
		return 0, errClosed
	case c.expired:
		return 0, os.ErrDeadlineExceeded
	case c.ended:
		return 0, io.ErrClosedPipe
	}
	c.in = append(c.in, p...)
	for {
		req, rest, ok := parseRequest(c.in)
		if !ok {
			return len(p), nil
		}
		c.in = rest
		raw, hang, closeAfter := c.srv.answer(req)
		if hang {
			continue
		}
		c.out = append(c.out, raw...)
		c.ended = c.ended || closeAfter
	}
}

func (c *fakeConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		switch {
		case c.closed:
			c.mu.Unlock()
			return 0, errClosed
		case len(c.out) > 0:
			n := copy(p, c.out)
			c.out = c.out[n:]
			c.mu.Unlock()
			return n, nil
		case c.expired:
			c.mu.Unlock()
			return 0, os.ErrDeadlineExceeded
		case c.ended:
			c.mu.Unlock()
			return 0, io.EOF
		}
		c.mu.Unlock()
		select {
		case c.srv.hungChan() <- struct{}{}:
		default:
		}
		<-c.wake // a hung answer: until Close or a deadline
	}
}

func (c *fakeConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.closed = true
		c.srv.mu.Lock()
		c.srv.open--
		c.srv.mu.Unlock()
		c.poke()
	}
	return nil
}

func (c *fakeConn) poke() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// SetDeadline: a deadline in the past (before 2001) ends blocked and later reads and writes,
// as the client's cut does; any other is ignored (the tests' time is the fake clock's).
func (c *fakeConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !t.IsZero() && t.Unix() < 1e9 {
		c.expired = true
		c.poke()
	}
	return nil
}

func (c *fakeConn) SetReadDeadline(t time.Time) error  { return c.SetDeadline(t) }
func (c *fakeConn) SetWriteDeadline(t time.Time) error { return c.SetDeadline(t) }
func (c *fakeConn) LocalAddr() net.Addr                { return fakeAddr{} }
func (c *fakeConn) RemoteAddr() net.Addr               { return fakeAddr{} }

type fakeAddr struct{}

func (fakeAddr) Network() string { return "fake" }
func (fakeAddr) String() string  { return "fake-telegram" }

// parseRequest cuts one whole request (head and Content-Length body) off the front of data.
func parseRequest(data []byte) (Request, []byte, bool) {
	head, rest, ok := bytes.Cut(data, []byte("\r\n\r\n"))
	if !ok {
		return Request{}, data, false
	}
	lines := strings.Split(string(head), "\r\n")
	req := Request{Headers: map[string]string{}}
	for _, l := range lines[1:] {
		name, value, _ := strings.Cut(l, ": ")
		req.Headers[name] = value
	}
	n, _ := strconv.Atoi(req.Headers["Content-Length"])
	if len(rest) < n {
		return Request{}, data, false
	}
	body := rest[:n]
	parts := strings.Split(lines[0], " ")
	if len(parts) == 3 {
		path := parts[1]
		prefix := "/bot" + Token() + "/"
		req.TokenOK = strings.HasPrefix(path, prefix)
		req.OtherTokenOK = strings.HasPrefix(path, "/bot"+OtherToken()+"/")
		if i := strings.LastIndex(path, "/"); i >= 0 {
			req.Method = path[i+1:]
		}
		req.Line = strings.ReplaceAll(strings.ReplaceAll(lines[0], Token(), "<token>"), OtherToken(), "<other-token>")
	}
	_ = json.Unmarshal(body, &req.Body)
	if id, ok := req.Body["chat_id"].(float64); ok {
		req.ChatID = int64(id)
	}
	req.Text, _ = req.Body["text"].(string)
	return req, rest[n:], true
}
