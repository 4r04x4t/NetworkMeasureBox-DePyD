package tg

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/secret"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

const hangLimit = 30 * time.Second

var start = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func token(t testing.TB) secret.Token {
	t.Helper()
	tok, ok := secret.NewToken([]byte(bottest.Token()))
	if !ok {
		t.Fatal("the fake token has not the token's form")
	}
	return tok
}

// bed is a client on a fake Telegram and a fake clock.
type bed struct {
	f   *bottest.FakeTelegram
	clk *tclock.FakeClock
	c   *Client
}

func newBed(t testing.TB, handler func(bottest.Request) bottest.Reply) *bed {
	f := &bottest.FakeTelegram{Handler: handler}
	clk := tclock.New(start, nil)
	dial := func(ctx context.Context) (net.Conn, Outcome) {
		conn, err := f.Dial(ctx)
		if err != nil {
			return nil, Outcome(err.Error())
		}
		return conn, OK
	}
	return &bed{f: f, clk: clk, c: New(clk, dial, token(t))}
}

func reply(r bottest.Reply) func(bottest.Request) bottest.Reply {
	return func(bottest.Request) bottest.Reply { return r }
}

// Brief 5.6, B-R21 (TestNoParseMode): the request's form, the plain-text body, and one
// connection for requests that follow each other.
func TestSendMessageRequestForm(t *testing.T) {
	b := newBed(t, nil)
	text := "NMB: line \"down\"\nsince 12:00 \\ <b>not markup</b> \u00e1\u4e2d \x01"
	for range 2 {
		bottest.Equal(t, "the send", b.c.SendMessage(context.Background(), bottest.ChatA, text), Result{Outcome: OK})
	}
	reqs := b.f.Requests()
	dials, open, _ := b.f.Counts()
	bottest.Equal(t, "requests, dials, open connections", []int{len(reqs), dials, open}, []int{2, 1, 1})
	bottest.Equal(t, "connected", b.c.Connected(), true)
	r := reqs[0]
	bottest.Equal(t, "the request line", r.Line, "POST /bot<token>/sendMessage HTTP/1.1")
	bottest.Equal(t, "the token of the path", r.TokenOK, true)
	delete(r.Headers, "Content-Length")
	bottest.Equal(t, "the headers", r.Headers, map[string]string{"Host": Host, "User-Agent": "NetworkMeasureBox", "Content-Type": "application/json"})
	bottest.Equal(t, "the chat", r.ChatID, bottest.ChatA)
	bottest.Equal(t, "the text", r.Text, text)
	// no parse_mode: three members and no other
	bottest.Equal(t, "the body", r.Body, map[string]any{"chat_id": float64(bottest.ChatA), "text": text,
		"link_preview_options": map[string]any{"is_disabled": true}})
	b.c.Close()
	_, open, _ = b.f.Counts()
	bottest.Equal(t, "open connections after Close", open, 0)
	bottest.Equal(t, "connected after Close", b.c.Connected(), false)
}

// B-R21 (TestNoParseMode): no request names a parse mode, so Telegram reads no markup: a text
// with markup characters is sent as it is, as plain text.
func TestNoParseMode(t *testing.T) {
	b := newBed(t, nil)
	text := "<b>bold</b> *star* _under_ [link](http://localhost/) `code` &amp;"
	bottest.Equal(t, "the send", b.c.SendMessage(context.Background(), bottest.ChatA, text).Outcome, OK)
	r := b.f.Requests()[0]
	bottest.Equal(t, "the text", r.Text, text)
	for _, member := range []string{"parse_mode", "entities", "reply_markup"} {
		if _, has := r.Body[member]; has {
			t.Errorf("the request names %s", member)
		}
	}
}

// B-R15, brief 5.6: each status and body has its outcome; a 429's retry_after is taken inside
// its bounds only; an answer that ends the connection makes the next request dial again.
func TestOutcomes(t *testing.T) {
	for _, c := range outcomeCases() {
		b := newBed(t, reply(c.rep))
		if res := b.c.SendMessage(context.Background(), bottest.ChatA, "text"); res != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, res, c.want)
		}
		if bad := c.want.Outcome == BadAnswer || c.want.Outcome == Offline; bad && b.c.Connected() {
			t.Errorf("%s: the connection is kept after a bad answer", c.name)
		}
	}
	b := newBed(t, reply(bottest.Reply{Close: true}))
	for range 2 {
		if res := b.c.SendMessage(context.Background(), bottest.ChatA, "text"); res.Outcome != OK {
			t.Fatalf("after Connection: close: %+v", res)
		}
	}
	if dials, _, maxOpen := b.f.Counts(); dials != 2 || maxOpen != 1 {
		t.Errorf("%d dials, %d open at once", dials, maxOpen)
	}
}

// outcomeCase is one answer and the result it must give.
type outcomeCase struct {
	name string
	rep  bottest.Reply
	want Result
}

//nmb:allow-long one line per answer
func outcomeCases() []outcomeCase {
	return []outcomeCase{
		{"ok", bottest.Reply{}, Result{Outcome: OK}},
		{"ok chunked", bottest.Reply{Chunked: true}, Result{Outcome: OK}},
		{"401", bottest.Reply{Status: 401, Body: bottest.ErrorBody(401, 0)}, Result{Outcome: Unauthorized}},
		{"404", bottest.Reply{Status: 404, Body: bottest.ErrorBody(404, 0)}, Result{Outcome: Unauthorized}},
		{"403", bottest.Reply{Status: 403, Body: bottest.ErrorBody(403, 0)}, Result{Outcome: ChatRefused}},
		{"400", bottest.Reply{Status: 400, Body: bottest.ErrorBody(400, 0)}, Result{Outcome: ChatRefused}},
		{"429 with a wait", bottest.Reply{Status: 429, Body: bottest.ErrorBody(429, 30)}, Result{Outcome: RateLimited, RetryAfter: 30 * time.Second}},
		{"429 chunked", bottest.Reply{Status: 429, Body: bottest.ErrorBody(429, 3600), Chunked: true}, Result{Outcome: RateLimited, RetryAfter: time.Hour}},
		{"429 without a wait", bottest.Reply{Status: 429, Body: bottest.ErrorBody(429, 0)}, Result{Outcome: RateLimited}},
		{"429 with a wait over the bound", bottest.Reply{Status: 429, Body: bottest.ErrorBody(429, 3601)}, Result{Outcome: RateLimited}},
		{"429 with a negative wait", bottest.Reply{Status: 429, Body: `{"ok":false,"error_code":429,"parameters":{"retry_after":-5}}`}, Result{Outcome: RateLimited}},
		{"429 with a body that is no JSON", bottest.Reply{Status: 429, Body: "slow down"}, Result{Outcome: RateLimited}},
		{"500", bottest.Reply{Status: 500, Body: bottest.ErrorBody(500, 0)}, Result{Outcome: ServerError}},
		{"502 with a page", bottest.Reply{Status: 502, Body: "<html>bad gateway</html>"}, Result{Outcome: ServerError}},
		{"409", bottest.Reply{Status: 409, Body: bottest.ErrorBody(409, 0)}, Result{Outcome: ServerError}},
		{"200 with an error code", bottest.Reply{Body: bottest.ErrorBody(403, 0)}, Result{Outcome: ChatRefused}},
		{"200 not ok and no code", bottest.Reply{Body: `{"ok":false}`}, Result{Outcome: BadAnswer}},
		{"200 without ok", bottest.Reply{Body: `{"result":{}}`}, Result{Outcome: BadAnswer}},
		{"200 no JSON", bottest.Reply{Body: "hello"}, Result{Outcome: BadAnswer}},
		{"200 ok as text", bottest.Reply{Body: `{"ok":"true"}`}, Result{Outcome: BadAnswer}},
		{"100", bottest.Reply{Status: 100}, Result{Outcome: BadAnswer}},
		{"no HTTP", bottest.Reply{Raw: "SSH-2.0-other\r\n\r\n"}, Result{Outcome: BadAnswer}},
		{"HTTP/2 preface", bottest.Reply{Raw: "HTTP/2.0 200 OK\r\nContent-Length: 0\r\n\r\n"}, Result{Outcome: BadAnswer}},
		{"no length", bottest.Reply{Raw: "HTTP/1.1 200 OK\r\n\r\n" + bottest.OKBody}, Result{Outcome: BadAnswer}},
		{"length and chunked", bottest.Reply{Raw: "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nTransfer-Encoding: chunked\r\n\r\n{}"}, Result{Outcome: BadAnswer}},
		{"two lengths", bottest.Reply{Raw: "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nContent-Length: 2\r\n\r\n{}"}, Result{Outcome: BadAnswer}},
		{"a cut answer", bottest.Reply{Raw: "HTTP/1.1 200 OK\r\nContent-Length: 200\r\n\r\n{", Close: true}, Result{Outcome: Offline}},
		{"no answer and the end", bottest.Reply{Raw: "H", Close: true}, Result{Outcome: Offline}},
	}
}

// B-R12, attack test 6: a redirect is a bad answer; nothing follows it.
func TestRedirectNotFollowed(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		elsewhere := "http://" + reserved.Host("elsewhere") + "/bot/sendMessage"
		b := newBed(t, reply(bottest.Reply{Raw: fmt.Sprintf("HTTP/1.1 %d Moved\r\nLocation: %s\r\nContent-Length: %d\r\n\r\n%s",
			status, elsewhere, len(bottest.OKBody), bottest.OKBody)}))
		if res := b.c.SendMessage(context.Background(), bottest.ChatA, "text"); res.Outcome != BadAnswer {
			t.Errorf("%d: %+v", status, res)
		}
		if dials, open, _ := b.f.Counts(); dials != 1 || open != 0 || len(b.f.Requests()) != 1 {
			t.Errorf("%d: %d dials, %d open, %d requests", status, dials, open, len(b.f.Requests()))
		}
	}
}

// B-R05, attack test 11: an answer over a bound is dropped and the connection closed.
func TestOversizedAnswerIsDropped(t *testing.T) {
	big := `{"ok":true,"result":"` + strings.Repeat("a", MaxBodyBytes) + `"}`
	fits := `{"ok":true,"result":"` + strings.Repeat("a", MaxBodyBytes-len(`{"ok":true,"result":""}`)) + `"}`
	headers := func(n int) string { return strings.Repeat("X-Filler: 1\r\n", n) }
	cases := map[string]struct {
		rep  bottest.Reply
		want Outcome
	}{
		"a body of the bound":        {bottest.Reply{Body: fits}, OK},
		"a body over the bound":      {bottest.Reply{Body: big}, BadAnswer},
		"chunks of the bound":        {bottest.Reply{Body: fits, Chunked: true}, OK},
		"chunks over the bound":      {bottest.Reply{Body: big, Chunked: true}, BadAnswer},
		"a chunk size of 2 GiB":      {bottest.Reply{Raw: "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n7fffffff\r\n{}"}, BadAnswer},
		"a chunk size over 31 bits":  {bottest.Reply{Raw: "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nffffffffff\r\n{}"}, BadAnswer},
		"a length over int":          {bottest.Reply{Raw: "HTTP/1.1 200 OK\r\nContent-Length: 99999999999999999999\r\n\r\n{}"}, BadAnswer},
		"a negative length":          {bottest.Reply{Raw: "HTTP/1.1 200 OK\r\nContent-Length: -1\r\n\r\n{}"}, BadAnswer},
		"29 more header lines":       {bottest.Reply{Raw: "HTTP/1.1 200 OK\r\n" + headers(29) + "Content-Length: 23\r\n\r\n" + bottest.OKBody}, OK},
		"33 header lines":            {bottest.Reply{Raw: "HTTP/1.1 200 OK\r\n" + headers(32) + "Content-Length: 23\r\n\r\n" + bottest.OKBody}, BadAnswer},
		"a header line over 4 KiB":   {bottest.Reply{Raw: "HTTP/1.1 200 OK\r\nX-Long: " + strings.Repeat("a", 5000) + "\r\nContent-Length: 23\r\n\r\n" + bottest.OKBody}, BadAnswer},
		"a head over 8 KiB":          {bottest.Reply{Raw: "HTTP/1.1 200 OK\r\n" + strings.Repeat("X-Long: "+strings.Repeat("a", 900)+"\r\n", 10) + "Content-Length: 23\r\n\r\n" + bottest.OKBody}, BadAnswer},
		"a status line without end":  {bottest.Reply{Raw: "HTTP/1.1 200 " + strings.Repeat("a", 9000)}, BadAnswer},
		"a trailer over the head":    {bottest.Reply{Raw: "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n" + strings.Repeat("T: "+strings.Repeat("a", 900)+"\r\n", 10) + "\r\n"}, BadAnswer},
		"nesting of 9":               {bottest.Reply{Body: `{"ok":true,"result":{"a":[[[[[[[1]]]]]]]}}`}, BadAnswer},
		"nesting of 8":               {bottest.Reply{Body: `{"ok":true,"result":{"a":[[[[[[1]]]]]]}}`}, OK},
		"a number outside int64":     {bottest.Reply{Body: `{"ok":true,"result":{"n":9223372036854775808}}`}, BadAnswer},
		"the largest int64":          {bottest.Reply{Body: `{"ok":true,"result":{"n":9223372036854775807}}`}, OK},
		"text after the JSON object": {bottest.Reply{Body: bottest.OKBody + "x"}, BadAnswer},
	}
	for name, c := range cases {
		b := newBed(t, reply(c.rep))
		res := b.c.SendMessage(context.Background(), bottest.ChatA, "text")
		if res.Outcome != c.want {
			t.Errorf("%s: %+v, want %s", name, res, c.want)
		}
		if _, open, _ := b.f.Counts(); c.want == BadAnswer && open != 0 {
			t.Errorf("%s: the connection is kept", name)
		}
	}
}

// B-R21 (TestMessageFitsLimit, the client's half): a text that is empty or over 1,024 bytes is
// refused before a connection is made.
func TestTextBounds(t *testing.T) {
	b := newBed(t, nil)
	for _, text := range []string{"", strings.Repeat("a", MaxTextBytes+1)} {
		if res := b.c.SendMessage(context.Background(), bottest.ChatA, text); res.Outcome != TooLong {
			t.Errorf("%d bytes: %+v", len(text), res)
		}
	}
	if dials, _, _ := b.f.Counts(); dials != 0 {
		t.Errorf("%d dials for refused texts", dials)
	}
	if res := b.c.SendMessage(context.Background(), bottest.ChatA, strings.Repeat("a", MaxTextBytes)); res.Outcome != OK {
		t.Errorf("1,024 bytes: %+v", res)
	}
}

// A refused dial is offline or tls_untrusted, never a connection.
func TestDialOutcomes(t *testing.T) {
	for _, c := range []struct{ said, want Outcome }{{Offline, Offline}, {Untrusted, Untrusted}, {"anything else", Offline}, {OK, Offline}} {
		b := newBed(t, nil)
		b.f.DialErr = errors.New(string(c.said))
		if res := b.c.SendMessage(context.Background(), bottest.ChatA, "text"); res.Outcome != c.want || b.c.Connected() {
			t.Errorf("dial said %q: %+v", c.said, res)
		}
	}
}

// Brief 5.6: an answer that does not come ends the request after 10 s on the clock, when Close
// is called (the daemon's stop), and when the context ends; each closes the connection.
func TestOpenRequestIsCut(t *testing.T) {
	cuts := map[string]func(b *bed, cancel context.CancelFunc){
		"the read deadline": func(b *bed, _ context.CancelFunc) { b.clk.Advance(StepTimeout) },
		"Close":             func(b *bed, _ context.CancelFunc) { b.c.Close() },
		"the context":       func(_ *bed, cancel context.CancelFunc) { cancel() },
	}
	for name, cut := range cuts {
		b := newBed(t, reply(bottest.Reply{Hang: true}))
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan Result, 1)
		go func() { done <- b.c.SendMessage(ctx, bottest.ChatA, "text") }()
		hung := tier.RealDeadline(t, hangLimit)
		select {
		case <-b.f.Hung(): // the read waits: its bound is scheduled on the clock
		case <-hung.Done():
			t.Fatalf("%s: the request never waited for its answer", name)
		}
		if name == "the read deadline" {
			b.clk.Advance(StepTimeout - time.Millisecond)
			select {
			case res := <-done:
				t.Fatalf("cut before 10 s: %+v", res)
			default:
			}
			b.clk.Advance(time.Millisecond - StepTimeout + StepTimeout)
		} else {
			cut(b, cancel)
		}
		select {
		case res := <-done:
			if res.Outcome != Offline {
				t.Errorf("%s: %+v", name, res)
			}
		case <-hung.Done():
			t.Fatalf("%s: the request was not cut", name)
		}
		cancel()
		if _, open, _ := b.f.Counts(); open != 0 || b.c.Connected() {
			t.Errorf("%s: the connection is kept", name)
		}
	}
}

// B-R25, B-R07 (TestAllowedUpdatesAsked): the one getUpdates of --pair asks for messages only,
// without an offset and without waiting, and keeps numbers and one code of each update.
func TestGetUpdates(t *testing.T) {
	body := `{"ok":true,"result":[
	 {"update_id":10,"message":{"message_id":1,"date":1796040000,"text":"a private note","chat":{"id":4242,"type":"private","first_name":"Person"},"from":{"id":4242,"is_bot":false,"first_name":"Person","language_code":"hu"}}},
	 {"update_id":11,"message":{"date":1796040060,"chat":{"id":-1001,"type":"supergroup","title":"A group"},"from":{"id":4243,"is_bot":false}}},
	 {"update_id":12,"message":{"date":1796040070,"chat":{"id":77,"type":"private"},"from":{"id":77,"is_bot":true}}},
	 {"update_id":13,"message":{"date":1796040080,"chat":{"id":78,"type":"private"}}},
	 {"update_id":14,"edited_message":{"date":1796040090,"chat":{"id":4242,"type":"private"},"from":{"id":4242,"is_bot":false}}},
	 {"update_id":15,"message":{"date":1796040095,"chat":{"id":79,"type":"a type that does not exist"}}},
	 {"update_id":16,"callback_query":{"id":"1","data":"/speedtest","from":{"id":4242,"is_bot":false}}}
	]}`
	b := newBed(t, reply(bottest.Reply{Body: body}))
	ups, res := b.c.GetUpdates(context.Background())
	if res.Outcome != OK || len(ups) != 7 {
		t.Fatalf("%+v, %d updates", res, len(ups))
	}
	want := []Update{
		{ID: 10, Message: true, Date: 1796040000, ChatID: 4242, ChatType: "private", HasFrom: true, FromID: 4242},
		{ID: 11, Message: true, Date: 1796040060, ChatID: -1001, ChatType: "supergroup", HasFrom: true, FromID: 4243},
		{ID: 12, Message: true, Date: 1796040070, ChatID: 77, ChatType: "private", HasFrom: true, FromID: 77, FromIsBot: true},
		{ID: 13, Message: true, Date: 1796040080, ChatID: 78, ChatType: "private"},
		{ID: 14},
		{ID: 15, Message: true, Date: 1796040095, ChatID: 79},
		{ID: 16},
	}
	for i, u := range ups {
		if u != want[i] {
			t.Errorf("update %d: %+v, want %+v", i, u, want[i])
		}
	}
	r := b.f.Requests()[0]
	if r.Line != "POST /bot<token>/getUpdates HTTP/1.1" || len(r.Body) != 3 || r.Body["timeout"] != 0.0 || r.Body["limit"] != 20.0 ||
		fmt.Sprint(r.Body["allowed_updates"]) != "[message]" {
		t.Errorf("getUpdates asked with %q %v", r.Line, r.Body)
	}
	for name, body := range map[string]string{
		"an update without an id": `{"ok":true,"result":[{"message":{"date":1}}]}`,
		"an id as text":           `{"ok":true,"result":[{"update_id":"10"}]}`,
		"a date with a fraction":  `{"ok":true,"result":[{"update_id":1,"message":{"date":1.5}}]}`,
		"a chat id as text":       `{"ok":true,"result":[{"update_id":1,"message":{"chat":{"id":"4242"}}}]}`,
		"is_bot as a number":      `{"ok":true,"result":[{"update_id":1,"message":{"from":{"id":1,"is_bot":1}}}]}`,
		"101 updates":             `{"ok":true,"result":[` + strings.Repeat(`{"update_id":1},`, 100) + `{"update_id":1}]}`,
	} {
		b := newBed(t, reply(bottest.Reply{Body: body}))
		if ups, res := b.c.GetUpdates(context.Background()); res.Outcome != BadAnswer || ups != nil {
			t.Errorf("%s: %+v, %d updates", name, res, len(ups))
		}
	}
	b = newBed(t, reply(bottest.Reply{Status: 401, Body: bottest.ErrorBody(401, 0)}))
	if ups, res := b.c.GetUpdates(context.Background()); res.Outcome != Unauthorized || ups != nil {
		t.Errorf("401: %+v", res)
	}
}
