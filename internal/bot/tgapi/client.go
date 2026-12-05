// Package tgapi is the Telegram Bot API client of the general build's bot (package S-11g; brief
// S-11 4.1, 4.2, 4.8): net/http with the system's roots, one fixed base address, strict
// decoding of the few members the bot reads, and outcomes as codes.
//
// The token is part of every request's path (Telegram's design). It is put into the URL inside
// call, at send time, and the URL is never stored, logged or returned: an error of net/http
// (a *url.Error carries the URL) is turned into an outcome code here and dropped, so nothing
// this package returns can carry the token.
package tgapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/clock"
)

// BaseURL is Telegram's address. It is not a setting: a setting that moved the requests would
// send the token elsewhere (brief S-11 4.1 point 1).
const BaseURL = "https://api.telegram.org"

// Limits (brief S-11 4.1).
const (
	// MaxTextRunes is Telegram's limit of a message's text.
	MaxTextRunes = 4096
	// maxBody bounds an answer's body; 100 updates stay far below it.
	maxBody = 4 << 20
	// callTimeout bounds a normal call; a long poll gets its own timeout plus pollGrace.
	callTimeout = 10 * time.Second
	pollGrace   = 15 * time.Second
	// maxRetryAfter bounds Telegram's retry_after.
	maxRetryAfter = time.Hour
	// pollLimit is how many updates one getUpdates asks for.
	pollLimit = 100
)

// Client is one bot's client. Its methods may be called from several goroutines.
type Client struct {
	clk   clock.Clock
	base  string
	hc    *http.Client
	token secret.Token
	agent string

	mu        sync.Mutex
	connected bool
}

// New is the product's client: BaseURL, the system's roots, no proxy from the environment.
func New(clk clock.Clock, token secret.Token, agent string) *Client {
	tr := &http.Transport{
		Proxy:                 nil, // never from the environment (brief S-11 4.1 point 2)
		DialContext:           (&net.Dialer{Timeout: callTimeout}).DialContext,
		TLSHandshakeTimeout:   callTimeout,
		ResponseHeaderTimeout: 0, // bounded by the request's context instead (long polls)
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          2,
		ForceAttemptHTTP2:     true,
	}
	return NewAt(clk, BaseURL, &http.Client{Transport: tr}, token, agent)
}

// NewAt is the client on another base address and HTTP client: the tests' fake server. No
// setting, flag or variable reaches it; the product calls New.
func NewAt(clk clock.Clock, base string, hc *http.Client, token secret.Token, agent string) *Client {
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{clk: clk, base: base, hc: hc, token: token, agent: agent}
}

// Connected reports whether the last call reached Telegram.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

// Close drops the idle connections.
func (c *Client) Close() {
	c.hc.CloseIdleConnections()
	c.mu.Lock()
	c.connected = false
	c.mu.Unlock()
}

// envelope is Telegram's answer around every result.
type envelope struct {
	OK         bool            `json:"ok"`
	Result     json.RawMessage `json:"result"`
	ErrorCode  int             `json:"error_code"`
	Parameters *struct {
		RetryAfter int64 `json:"retry_after"`
	} `json:"parameters"`
}

// reply is one call's outcome with the decoded result and the answer's Date header.
type reply struct {
	tg.Result
	result json.RawMessage
	date   time.Time
}

// call sends method with the JSON body and reads the answer. timeout bounds the whole call.
func (c *Client) call(ctx context.Context, method string, body any, timeout time.Duration) reply {
	payload, err := json.Marshal(body)
	if err != nil {
		return reply{Result: tg.Result{Outcome: tg.BadAnswer}}
	}
	return c.post(ctx, method, "application/json", payload, timeout)
}

// post sends one request body of the given type to method.
func (c *Client) post(ctx context.Context, method, ctype string, payload []byte, timeout time.Duration) reply {
	ctx, cancel := c.clk.WithTimeout(ctx, timeout)
	defer cancel()
	url := make([]byte, 0, len(c.base)+80)
	url = append(url, c.base...)
	url = append(url, "/bot"...)
	url = c.token.AppendPath(url)
	url = append(url, '/')
	url = append(url, method...)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, string(url), bytes.NewReader(payload))
	clear(url)
	if err != nil {
		return reply{Result: tg.Result{Outcome: tg.BadAnswer}}
	}
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("User-Agent", c.agent)
	resp, err := c.hc.Do(req)
	if err != nil {
		c.setConnected(false)
		return reply{Result: tg.Result{Outcome: transportOutcome(err)}} // err holds the URL: dropped here
	}
	defer func() { _ = resp.Body.Close() }()
	c.setConnected(true)
	return read(resp)
}

func (c *Client) setConnected(v bool) {
	c.mu.Lock()
	c.connected = v
	c.mu.Unlock()
}

// transportOutcome maps an error of the transport to an outcome; the error itself is dropped.
func transportOutcome(err error) tg.Outcome {
	var verify *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	if errors.As(err, &verify) || errors.As(err, &unknown) || errors.As(err, &host) {
		return tg.Untrusted
	}
	return tg.Offline
}

// read decodes the answer: the status, the envelope, the Date header.
func read(resp *http.Response) reply {
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return reply{Result: tg.Result{Outcome: tg.Offline}}
	}
	if len(data) > maxBody {
		return reply{Result: tg.Result{Outcome: tg.BadAnswer}}
	}
	var env envelope
	if json.Unmarshal(data, &env) != nil {
		env = envelope{}
	}
	r := reply{Result: byStatus(resp.StatusCode, env)}
	if r.Outcome == tg.OK {
		if !env.OK {
			r.Outcome = tg.BadAnswer
		}
		r.result = env.Result
	}
	if d, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
		r.date = d
	}
	return r
}

// byStatus is the outcome of an HTTP status (brief S-11 4.1 point 7).
func byStatus(code int, env envelope) tg.Result {
	switch {
	case code == http.StatusOK:
		return tg.Result{Outcome: tg.OK}
	case code == http.StatusUnauthorized || code == http.StatusNotFound:
		return tg.Result{Outcome: tg.Unauthorized}
	case code == http.StatusForbidden || code == http.StatusBadRequest:
		return tg.Result{Outcome: tg.ChatRefused}
	case code == http.StatusTooManyRequests:
		r := tg.Result{Outcome: tg.RateLimited}
		if env.Parameters != nil && env.Parameters.RetryAfter > 0 {
			r.RetryAfter = min(time.Duration(env.Parameters.RetryAfter)*time.Second, maxRetryAfter)
		}
		return r
	case code == http.StatusConflict:
		return tg.Result{Outcome: Conflict}
	case code >= 300 && code < 400:
		return tg.Result{Outcome: tg.BadAnswer}
	}
	return tg.Result{Outcome: tg.ServerError}
}

// Conflict means 409, a webhook is set or another program polls the same token.
const Conflict tg.Outcome = "conflict"

// errNotText is a text that cannot be sent.
var errNotText = errors.New("tgapi: text empty or too long")

// checkText: 1 to MaxTextRunes characters of valid UTF-8.
func checkText(text string) error {
	n := 0
	for range text {
		n++
	}
	if n == 0 || n > MaxTextRunes {
		return errNotText
	}
	return nil
}

// SendMessage sends a plain text (no parse mode: nothing in it is markup) without a link
// preview. It is the bot.Sender of the alert engine and of the command answers.
func (c *Client) SendMessage(ctx context.Context, chatID int64, text string) tg.Result {
	return c.SendKeyboard(ctx, chatID, text, nil)
}

// Button is one inline button: its label and either the command text a press sends back or,
// for Copy, a text a press puts on the person's clipboard (Bot API copy_text; nothing is sent
// back to the bot).
type Button struct {
	Text string    `json:"text"`
	Data string    `json:"callback_data,omitempty"`
	Copy *CopyText `json:"copy_text,omitempty"`
}

// CopyText is the text a copy button copies (Telegram: 1..256 characters).
type CopyText struct {
	Text string `json:"text"`
}

// Keyboard is an inline keyboard: rows of buttons.
type Keyboard [][]Button

// Limits of a keyboard (Telegram: callback_data 1..64 bytes).
const (
	maxButtonData  = 64
	maxButtonText  = 64
	maxButtonCount = 32
	maxCopyText    = 256
)

// valid: every button has a label and either data or a copy text within the limits, and there
// are not too many.
func (k Keyboard) valid() bool {
	n := 0
	for _, row := range k {
		for _, b := range row {
			n++
			if b.Text == "" || len(b.Text) > maxButtonText || !b.action() {
				return false
			}
		}
	}
	return n <= maxButtonCount
}

// action: exactly one of the data (1..64 bytes) and the copy text (1..256 characters).
func (b Button) action() bool {
	if b.Copy == nil {
		return b.Data != "" && len(b.Data) <= maxButtonData
	}
	n := utf8.RuneCountInString(b.Copy.Text)
	return b.Data == "" && n > 0 && n <= maxCopyText
}

// SendKeyboard is SendMessage with an inline keyboard under the text (none when kb is empty).
func (c *Client) SendKeyboard(ctx context.Context, chatID int64, text string, kb Keyboard) tg.Result {
	if checkText(text) != nil {
		return tg.Result{Outcome: tg.TooLong}
	}
	if !kb.valid() {
		return tg.Result{Outcome: tg.BadAnswer}
	}
	type markup struct {
		Inline Keyboard `json:"inline_keyboard"`
	}
	body := struct {
		ChatID  int64  `json:"chat_id"`
		Text    string `json:"text"`
		Preview struct {
			Disabled bool `json:"is_disabled"`
		} `json:"link_preview_options"`
		Markup *markup `json:"reply_markup,omitempty"`
	}{ChatID: chatID, Text: text}
	body.Preview.Disabled = true
	if len(kb) > 0 {
		body.Markup = &markup{Inline: kb}
	}
	return c.call(ctx, "sendMessage", body, callTimeout).Result
}

// AnswerCallback ends a button's waiting mark (answerCallbackQuery without a text).
func (c *Client) AnswerCallback(ctx context.Context, id string) tg.Result {
	if id == "" || len(id) > maxCallbackID {
		return tg.Result{Outcome: tg.BadAnswer}
	}
	return c.call(ctx, "answerCallbackQuery", struct {
		ID string `json:"callback_query_id"`
	}{ID: id}, callTimeout).Result
}

// Me is getMe's answer: the bot's id and username.
type Me struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

// GetMe asks who the bot is.
func (c *Client) GetMe(ctx context.Context) (Me, tg.Result) {
	r := c.call(ctx, "getMe", struct{}{}, callTimeout)
	var me Me
	if r.Outcome == tg.OK && (json.Unmarshal(r.result, &me) != nil || me.ID <= 0 || me.Username == "") {
		r.Outcome = tg.BadAnswer
	}
	return me, r.Result
}

// Batch is one getUpdates answer: the updates and the answer's Date header (zero: none).
type Batch struct {
	Updates []Update
	Date    time.Time
}

// GetUpdates is one long poll from offset, waiting up to wait for an update. Only messages and
// button presses are asked for (brief S-11 4.2; package S-11h added the buttons).
func (c *Client) GetUpdates(ctx context.Context, offset int64, wait time.Duration) (Batch, tg.Result) {
	body := struct {
		Offset  int64    `json:"offset"`
		Limit   int      `json:"limit"`
		Timeout int64    `json:"timeout"`
		Allowed []string `json:"allowed_updates"`
	}{Offset: offset, Limit: pollLimit, Timeout: int64(wait / time.Second), Allowed: []string{"message", "callback_query"}}
	r := c.call(ctx, "getUpdates", body, wait+pollGrace)
	if r.Outcome != tg.OK {
		return Batch{}, r.Result
	}
	ups, err := decodeUpdates(r.result)
	if err != nil {
		return Batch{}, tg.Result{Outcome: tg.BadAnswer}
	}
	return Batch{Updates: ups, Date: r.date}, r.Result
}
