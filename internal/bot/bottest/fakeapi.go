package bottest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"
)

// APIDate is the fake's Date header unless SetDate changes it: a fixed time, so that no test
// reads the wall clock.
func APIDate() time.Time { return time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC) }

// FakeAPI is the general build's fake Telegram (package S-11g): an HTTP server on the loopback
// that answers the Bot API methods the bot uses, records every request, and checks the
// token in the path. No request leaves the machine; the real api.telegram.org is never asked.
type FakeAPI struct {
	Server *httptest.Server

	mu       sync.Mutex
	token    string
	sent     []Sent
	updates  [][]byte // getUpdates answers waiting, each a JSON array
	status   map[string]APIReply
	requests []string // method names in order
	paths    []string
	polls    int
	pollWake chan struct{}
	date     time.Time
	changed  chan struct{} // closed and replaced after every request
}

// Wait waits until cond holds after a request, or ctx ends (false).
func (f *FakeAPI) Wait(ctx context.Context, cond func() bool) bool {
	for {
		f.mu.Lock()
		ch := f.changed
		f.mu.Unlock()
		if cond() {
			return true
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return cond()
		}
	}
}

// touch wakes the waiters.
func (f *FakeAPI) touch() {
	f.mu.Lock()
	close(f.changed)
	f.changed = make(chan struct{})
	f.mu.Unlock()
}

// SetDate sets the Date header of the answers; a zero time leaves the header out.
func (f *FakeAPI) SetDate(t time.Time) {
	f.mu.Lock()
	f.date = t
	f.mu.Unlock()
}

// Sent is one sendMessage request.
type Sent struct {
	ChatID int64
	Text   string
	// Buttons are the inline buttons' data, row after row (package S-11h); a copy button is
	// "copy:" and its text (SUPPORT).
	Buttons []string
	// Photo is the uploaded image's bytes (sendPhoto; Text is then the caption), Protected
	// its protect_content; Deleted is a deleteMessage's message id (Text empty).
	Photo     []byte
	Protected bool
	Deleted   int64
}

// APIReply forces a method's answer: an HTTP status and a body.
type APIReply struct {
	Status int
	Body   string
}

// StartAPI serves the fake for token.
func StartAPI(token string) *FakeAPI {
	f := &FakeAPI{token: token, status: map[string]APIReply{}, pollWake: make(chan struct{}, 1), date: APIDate(), changed: make(chan struct{})}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

// StartAPITLS is StartAPI over TLS with the test server's own certificate (its Client trusts
// it): the product's transport, HTTPS, in the seccomp test.
func StartAPITLS(token string) *FakeAPI {
	f := &FakeAPI{token: token, status: map[string]APIReply{}, pollWake: make(chan struct{}, 1), date: APIDate(), changed: make(chan struct{})}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	return f
}

// Close stops the server.
func (f *FakeAPI) Close() { f.Server.Close() }

// Force makes method answer r until Force is called with a zero APIReply.
func (f *FakeAPI) Force(method string, r APIReply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Status == 0 {
		delete(f.status, method)
		return
	}
	f.status[method] = r
}

// Queue adds one getUpdates answer: a JSON array of updates.
func (f *FakeAPI) Queue(updates string) {
	f.mu.Lock()
	f.updates = append(f.updates, []byte(updates))
	f.mu.Unlock()
	select {
	case f.pollWake <- struct{}{}:
	default:
	}
}

// Sent is every sendMessage so far.
func (f *FakeAPI) Sent() []Sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Sent(nil), f.sent...)
}

// Requests are the method names in order; Paths the raw request paths.
func (f *FakeAPI) Requests() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...), append([]string(nil), f.paths...)
}

// Polls is how many getUpdates calls were answered.
func (f *FakeAPI) Polls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.polls
}

func (f *FakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	prefix := "/bot" + f.token + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.Error(w, `{"ok":false,"error_code":401}`, http.StatusUnauthorized)
		return
	}
	method := strings.TrimPrefix(r.URL.Path, prefix)
	defer f.touch()
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	f.mu.Lock()
	f.requests = append(f.requests, method)
	f.paths = append(f.paths, r.URL.Path)
	forced, isForced := f.status[method]
	date := f.date
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if date.IsZero() {
		w.Header()["Date"] = nil // the server writes no Date header then
	} else {
		w.Header().Set("Date", date.Format(http.TimeFormat))
	}
	if isForced {
		w.WriteHeader(forced.Status)
		_, _ = io.WriteString(w, forced.Body)
		return
	}
	switch method {
	case "getMe":
		_, _ = io.WriteString(w, `{"ok":true,"result":{"id":4200,"is_bot":true,"username":"nmb_test_bot"}}`)
	case "sendMessage":
		f.sendMessage(w, body)
	case "getUpdates":
		f.getUpdates(w, r)
	case "sendPhoto":
		f.sendPhoto(w, r, body)
	case "deleteMessage":
		var m struct {
			ChatID int64 `json:"chat_id"`
			ID     int64 `json:"message_id"`
		}
		_ = json.Unmarshal(body, &m)
		f.mu.Lock()
		f.sent = append(f.sent, Sent{ChatID: m.ChatID, Deleted: m.ID})
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
	case "answerCallbackQuery":
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":404}`)
	}
}

func (f *FakeAPI) sendMessage(w http.ResponseWriter, body []byte) {
	var m struct {
		ChatID int64  `json:"chat_id"`
		Text   string `json:"text"`
		Markup *struct {
			Inline [][]fakeButton `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	if json.Unmarshal(body, &m) != nil || m.ChatID == 0 || m.Text == "" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":400}`)
		return
	}
	sent := Sent{ChatID: m.ChatID, Text: m.Text}
	if m.Markup != nil {
		for _, row := range m.Markup.Inline {
			for _, b := range row {
				sent.Buttons = append(sent.Buttons, b.value())
			}
		}
	}
	f.mu.Lock()
	f.sent = append(f.sent, sent)
	f.mu.Unlock()
	_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1,"date":1,"chat":{"id":1,"type":"private"}}}`)
}

// sendPhoto reads the multipart upload: chat, caption, protection, buttons and the image.
func (f *FakeAPI) sendPhoto(w http.ResponseWriter, r *http.Request, body []byte) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	sent := Sent{}
	for p, err := mr.NextPart(); err == nil; p, err = mr.NextPart() {
		v, _ := io.ReadAll(io.LimitReader(p, 1<<20))
		switch p.FormName() {
		case "chat_id":
			sent.ChatID, _ = strconv.ParseInt(string(v), 10, 64)
		case "caption":
			sent.Text = string(v)
		case "protect_content":
			sent.Protected = string(v) == "true"
		case "photo":
			sent.Photo = v
		case "reply_markup":
			sent.Buttons = buttonData(v)
		}
	}
	f.mu.Lock()
	f.sent = append(f.sent, sent)
	id := len(f.sent) + 100
	f.mu.Unlock()
	_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"date":1,"chat":{"id":1,"type":"private"}}}`, id)
}

// fakeButton is a sent inline button: its data, or the text a copy button copies.
type fakeButton struct {
	Data string `json:"callback_data"`
	Copy *struct {
		Text string `json:"text"`
	} `json:"copy_text"`
}

// value is the button's data, or "copy:" and the text of a copy button.
func (b fakeButton) value() string {
	if b.Copy != nil {
		return "copy:" + b.Copy.Text
	}
	return b.Data
}

// buttonData is the data of an inline keyboard's buttons, row after row.
func buttonData(markup []byte) []string {
	var m struct {
		Inline [][]fakeButton `json:"inline_keyboard"`
	}
	_ = json.Unmarshal(markup, &m)
	var out []string
	for _, row := range m.Inline {
		for _, b := range row {
			out = append(out, b.value())
		}
	}
	return out
}

// getUpdates answers the next queued batch, or waits for one until the request ends (a long
// poll that the client's context cuts).
func (f *FakeAPI) getUpdates(w http.ResponseWriter, r *http.Request) {
	for {
		f.mu.Lock()
		if len(f.updates) > 0 {
			next := f.updates[0]
			f.updates = f.updates[1:]
			f.polls++
			f.mu.Unlock()
			_, _ = io.WriteString(w, `{"ok":true,"result":`+string(next)+`}`)
			return
		}
		f.mu.Unlock()
		select {
		case <-f.pollWake:
		case <-r.Context().Done():
			return
		}
	}
}
