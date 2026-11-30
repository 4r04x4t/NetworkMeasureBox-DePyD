// Package tg is the Telegram bot's client (package RT-BOT-1, brief 5.6): its own HTTP/1.1 over
// a connection someone else opened and verified (internal/bot/tlsdial on the router, a
// scripted connection in the tests), one request at a time, with bounds on every read.
//
// What a call returns is a Result of codes and one duration. No error value, text of the
// server, header or body leaves this package, so nothing it returns can carry the token (which
// is part of the request's path by Telegram's design) or a text a stranger wrote.
package tg

import (
	"bufio"
	"context"
	"net"
	"sync"
	"time"

	"nmb/internal/bot/secret"
	"nmb/internal/clock"
)

// Outcome is the result code of a call.
type Outcome string

// The outcomes.
const (
	// OK: Telegram answered ok.
	OK Outcome = "ok"
	// Offline: no connection, or it was cut or timed out before the answer was read.
	Offline Outcome = "offline"
	// Untrusted: the server's certificate was refused (the dial function says so).
	Untrusted Outcome = "tls_untrusted"
	// BadAnswer: the answer is not one this reader takes (also every 3xx: no redirect is
	// followed).
	BadAnswer Outcome = "bad_answer"
	// Unauthorized: 401 or 404, the token is wrong or revoked.
	Unauthorized Outcome = "unauthorized"
	// ChatRefused: 403 or 400, this chat does not take the message (the user blocked the
	// bot, or the id is no chat of the bot's).
	ChatRefused Outcome = "chat_refused"
	// RateLimited: 429; RetryAfter is Telegram's wait when it named one.
	RateLimited Outcome = "rate_limited"
	// ServerError: 5xx and every other status.
	ServerError Outcome = "server_error"
	// TooLong: the text is over MaxTextBytes or empty; nothing was sent.
	TooLong Outcome = "too_long"
)

// Result is what a call returns.
type Result struct {
	Outcome    Outcome
	RetryAfter time.Duration // of a 429; 0: none named
}

// StepTimeout bounds the dial, the write and the read of one request, each (brief 5.6).
const StepTimeout = 10 * time.Second

// pairLimit is how many updates --pair asks for (brief 5.2).
const pairLimit = 20

// DialFunc opens the verified connection. A refusal is Offline or Untrusted, and no connection.
type DialFunc func(ctx context.Context) (net.Conn, Outcome)

// Client is one connection's worth of requests. Its methods are called from one goroutine;
// Close may be called from another to cut an open request.
type Client struct {
	clk   clock.Clock
	dial  DialFunc
	token secret.Token

	mu   sync.Mutex
	conn net.Conn
	br   *bufio.Reader
}

// New makes a client.
func New(clk clock.Clock, dial DialFunc, token secret.Token) *Client {
	return &Client{clk: clk, dial: dial, token: token}
}

// Connected reports whether a connection is kept.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil
}

// Close closes the kept connection, if any; an open request ends as Offline.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.drop()
}

// drop closes and forgets the connection (the lock is held).
func (c *Client) drop() {
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn, c.br = nil, nil
	}
}

// SendMessage sends text to one chat.
func (c *Client) SendMessage(ctx context.Context, chatID int64, text string) Result {
	if len(text) == 0 || len(text) > MaxTextBytes {
		return Result{Outcome: TooLong}
	}
	res, _ := c.call(ctx, methodSend, sendBody(chatID, text))
	return res
}

// GetUpdates asks once for the waiting updates without confirming any (--pair).
func (c *Client) GetUpdates(ctx context.Context) ([]Update, Result) {
	res, ans := c.call(ctx, methodUpdates, updatesBody(pairLimit))
	if res.Outcome != OK {
		return nil, res
	}
	return ans.updates, res
}

// call makes one request and reads its answer. Any failure closes the connection.
func (c *Client) call(ctx context.Context, method string, body []byte) (Result, answer) {
	conn, br, out := c.connection(ctx)
	if out != OK {
		return Result{Outcome: out}, answer{}
	}
	resp, err := c.exchange(ctx, conn, br, method, body)
	if err != nil {
		c.Close()
		if err == errAnswer {
			return Result{Outcome: BadAnswer}, answer{}
		}
		return Result{Outcome: Offline}, answer{}
	}
	if !resp.keep {
		c.Close()
	}
	res, ans := classify(resp)
	if res.Outcome == BadAnswer {
		c.Close()
	}
	return res, ans
}

// connection is the kept connection, or a new one.
func (c *Client) connection(ctx context.Context) (net.Conn, *bufio.Reader, Outcome) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		return c.conn, c.br, OK
	}
	ctx, cancel := c.clk.WithTimeout(ctx, StepTimeout)
	defer cancel()
	conn, out := c.dial(ctx)
	if conn == nil || out != OK {
		if conn != nil {
			_ = conn.Close()
		}
		if out != Untrusted {
			out = Offline
		}
		return nil, nil, out
	}
	c.conn, c.br = conn, bufio.NewReaderSize(conn, readerBytes)
	return c.conn, c.br, OK
}

// pastDeadline is a deadline that has passed: it wakes a blocked read or write at once,
// without a reading of the wall clock (the bound itself is the clock's context).
func pastDeadline() time.Time { return time.Unix(1, 0) }

// exchange writes the request and reads the answer, each bounded by StepTimeout on the clock
// and cut when ctx ends.
func (c *Client) exchange(ctx context.Context, conn net.Conn, br *bufio.Reader, method string, body []byte) (response, error) {
	step := func(fn func() error) error {
		sctx, cancel := c.clk.WithTimeout(ctx, StepTimeout)
		defer cancel()
		stop := context.AfterFunc(sctx, func() { _ = conn.SetDeadline(pastDeadline()) })
		defer stop()
		return fn()
	}
	if err := step(func() error { return writeRequest(conn, c.token, method, body) }); err != nil {
		return response{}, errOffline
	}
	var resp response
	err := step(func() (err error) {
		resp, err = readResponse(br)
		return err
	})
	if err != nil && ctx.Err() != nil {
		return response{}, errOffline
	}
	return resp, err
}

// classify turns an answer into a result (the mapping is in the Outcome constants).
func classify(resp response) (Result, answer) {
	ans, err := parseAnswer(resp.body)
	switch s := resp.status; {
	case s >= 300 && s < 400, s < 200:
		return Result{Outcome: BadAnswer}, answer{}
	case s >= 200 && s < 300:
		if err != nil || (!ans.ok && ans.errorCode == 0) {
			return Result{Outcome: BadAnswer}, answer{}
		}
		if ans.ok {
			return Result{Outcome: OK}, ans
		}
		return byCode(int(ans.errorCode), ans), answer{} // #nosec G115 -- compared with small constants only
	default:
		if err != nil {
			ans = answer{}
		}
		return byCode(s, ans), answer{}
	}
}

// byCode maps an HTTP status or Telegram's error_code.
func byCode(code int, ans answer) Result {
	switch {
	case code == 401 || code == 404:
		return Result{Outcome: Unauthorized}
	case code == 403 || code == 400:
		return Result{Outcome: ChatRefused}
	case code == 429:
		return Result{Outcome: RateLimited, RetryAfter: time.Duration(ans.retryAfter) * time.Second}
	}
	return Result{Outcome: ServerError}
}
