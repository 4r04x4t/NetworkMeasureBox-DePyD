package tgapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/testbed/host"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

func token(t *testing.T) secret.Token {
	t.Helper()
	tok, ok := secret.NewToken([]byte(bottest.Token()))
	if !ok {
		t.Fatal("the test token is refused")
	}
	return tok
}

func fake(t *testing.T) (*bottest.FakeAPI, *Client) {
	t.Helper()
	f := bottest.StartAPI(bottest.Token())
	t.Cleanup(f.Close)
	return f, NewAt(tclock.New(bottest.APIDate(), nil), f.Server.URL, f.Server.Client(), token(t), "test-agent")
}

// Brief S-11 4.1 point 1: the product's base is Telegram's, fixed in the code.
func TestBaseFixed(t *testing.T) {
	if BaseURL != "https://"+tg.Host {
		t.Fatalf("base %q", BaseURL)
	}
	c := New(tclock.New(bottest.APIDate(), nil), token(t), "x")
	if c.base != BaseURL || c.hc.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("New does not use the fixed base without a proxy")
	}
}

// The calls reach the fake with the token in the path, and the answers are read.
func TestCallsAgainstFakeTelegram(t *testing.T) {
	f, c := fake(t)
	ctx := context.Background()
	me, r := c.GetMe(ctx)
	if r.Outcome != tg.OK || me.Username != "nmb_test_bot" {
		t.Fatalf("getMe: %v %+v", r, me)
	}
	if r := c.SendMessage(ctx, bottest.ChatA, "hello"); r.Outcome != tg.OK {
		t.Fatalf("sendMessage: %v", r)
	}
	f.Queue(`[{"update_id":7,"message":{"message_id":3,"date":1700000000,"chat":{"id":4242,"type":"private"},` +
		`"from":{"id":4242,"is_bot":false,"language_code":"de"},"text":"/status","unknown_member":{"x":1}}}]`)
	b, r := c.GetUpdates(ctx, 0, time.Second)
	if r.Outcome != tg.OK || len(b.Updates) != 1 || b.Updates[0].Message.Text != "/status" || b.Updates[0].Message.From.LanguageCode != "de" {
		t.Fatalf("getUpdates: %v %+v", r, b)
	}
	if !b.Date.Equal(bottest.APIDate()) {
		t.Errorf("date %v", b.Date)
	}
	sent := f.Sent()
	if len(sent) != 1 || sent[0].ChatID != bottest.ChatA || sent[0].Text != "hello" {
		t.Errorf("sent %+v", sent)
	}
	if !c.Connected() {
		t.Error("not connected after answers")
	}
}

// Brief S-11 4.1 point 7: every status is an outcome code; retry_after is read and bounded.
func TestOutcomes(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   tg.Outcome
		retry  time.Duration
	}{
		{401, `{"ok":false,"error_code":401}`, tg.Unauthorized, 0},
		{403, `{"ok":false}`, tg.ChatRefused, 0},
		{409, `{"ok":false}`, Conflict, 0},
		{429, `{"ok":false,"parameters":{"retry_after":7}}`, tg.RateLimited, 7 * time.Second},
		{429, `{"ok":false,"parameters":{"retry_after":999999}}`, tg.RateLimited, time.Hour},
		{500, `oops`, tg.ServerError, 0},
		{302, ``, tg.BadAnswer, 0},
		{200, `not json`, tg.BadAnswer, 0},
		{200, `{"ok":false}`, tg.BadAnswer, 0},
	}
	f, c := fake(t)
	for _, tc := range cases {
		f.Force("sendMessage", bottest.APIReply{Status: tc.status, Body: tc.body})
		r := c.SendMessage(context.Background(), bottest.ChatA, "x")
		if r.Outcome != tc.want || r.RetryAfter != tc.retry {
			t.Errorf("%d %s: %+v, want %s %v", tc.status, tc.body, r, tc.want, tc.retry)
		}
	}
}

// An answer over the body limit is refused, not read whole.
func TestBodyLimit(t *testing.T) {
	f, c := fake(t)
	f.Force("getMe", bottest.APIReply{Status: 200, Body: `{"ok":true,"result":"` + strings.Repeat("a", maxBody) + `"}`})
	if _, r := c.GetMe(context.Background()); r.Outcome != tg.BadAnswer {
		t.Fatalf("oversized: %v", r)
	}
}

// Update ids must grow and be in range; anything else is a bad answer.
func TestUpdatesChecked(t *testing.T) {
	f, c := fake(t)
	for _, body := range []string{`[{"update_id":5},{"update_id":5}]`, `[{"update_id":-1}]`, `[{"update_id":9007199254740992}]`, `{"x":1}`} {
		f.Queue(body)
		if _, r := c.GetUpdates(context.Background(), 0, time.Second); r.Outcome != tg.BadAnswer {
			t.Errorf("%s: %v", body, r)
		}
	}
}

// QB 7, brief S-11 4.8: no outcome of a failed call carries the token, also when the transport
// error held the whole URL; an untrusted certificate is its own outcome.
func TestNoTokenInFailures(t *testing.T) {
	f, c := fake(t)
	f.Close()
	r := c.SendMessage(context.Background(), bottest.ChatA, "x")
	if r.Outcome != tg.Offline {
		t.Fatalf("closed server: %v", r)
	}
	tls := httptest.NewTLSServer(http.NotFoundHandler())
	defer tls.Close()
	untrusted := NewAt(tclock.New(bottest.APIDate(), nil), tls.URL, &http.Client{}, token(t), "x")
	r2 := untrusted.SendMessage(context.Background(), bottest.ChatA, "x")
	if r2.Outcome != tg.Untrusted {
		t.Fatalf("self-signed server: %v", r2)
	}
	for _, v := range []any{r, r2, c, untrusted, token(t)} {
		for _, form := range []string{"%v", "%+v", "%#v", "%s"} {
			if leak := bottest.Leak(fmt.Sprintf(form, v)); leak != "" {
				t.Errorf("%s of %T shows %q", form, v, leak)
			}
		}
		if b, err := json.Marshal(v); err == nil && bottest.Leak(string(b)) != "" {
			t.Errorf("JSON of %T shows the token", v)
		}
	}
}

// Texts outside 1..4096 characters are not sent.
func TestTextLimits(t *testing.T) {
	f, c := fake(t)
	for _, text := range []string{"", strings.Repeat("é", MaxTextRunes+1)} {
		if r := c.SendMessage(context.Background(), bottest.ChatA, text); r.Outcome != tg.TooLong {
			t.Errorf("%d runes: %v", len([]rune(text)), r)
		}
	}
	if r := c.SendMessage(context.Background(), bottest.ChatA, strings.Repeat("é", MaxTextRunes)); r.Outcome != tg.OK {
		t.Errorf("4096 runes: %v", r)
	}
	if n := len(f.Sent()); n != 1 {
		t.Errorf("%d sent", n)
	}
}

// A message on behalf of a chat, through a bot or forwarded is relayed.
func TestRelayed(t *testing.T) {
	for body, want := range map[string]bool{
		`{"text":"/x"}`: false, `{"sender_chat":{"id":1}}`: true, `{"via_bot":{"id":1}}`: true,
		`{"forward_origin":{"type":"user"}}`: true, `{"is_automatic_forward":true}`: true,
	} {
		var m Message
		if err := json.Unmarshal([]byte(body), &m); err != nil || m.Relayed() != want {
			t.Errorf("%s: %v %v", body, m.Relayed(), err)
		}
	}
}

// S-11h: a keyboard goes as reply_markup; a keyboard over the limits is not sent; a press is
// decoded and answered; a press without an id is a bad answer.
func TestKeyboardsAndPresses(t *testing.T) {
	f, c := fake(t)
	ctx := context.Background()
	kb := Keyboard{{{Text: "Status", Data: "/status"}, {Text: "Ping", Data: "/ping"}}}
	if r := c.SendKeyboard(ctx, bottest.ChatA, "menu", kb); r.Outcome != tg.OK {
		t.Fatalf("keyboard: %v", r)
	}
	for _, bad := range []Keyboard{{{{Text: "", Data: "/x"}}}, {{{Text: "x", Data: strings.Repeat("a", 65)}}}} {
		if r := c.SendKeyboard(ctx, bottest.ChatA, "menu", bad); r.Outcome != tg.BadAnswer {
			t.Errorf("bad keyboard sent: %v", r)
		}
	}
	if sent := f.Sent(); len(sent) != 1 || !slices.Equal(sent[0].Buttons, []string{"/status", "/ping"}) {
		t.Fatalf("sent %+v", sent)
	}
	f.Queue(`[{"update_id":8,"callback_query":{"id":"55","from":{"id":4242},"data":"/ping","message":{"message_id":2,"chat":{"id":4242,"type":"private"}}}}]`)
	b, r := c.GetUpdates(ctx, 0, time.Second)
	if r.Outcome != tg.OK || len(b.Updates) != 1 || b.Updates[0].Callback == nil || b.Updates[0].Callback.Data != "/ping" ||
		b.Updates[0].Callback.Message.Chat.ID != 4242 {
		t.Fatalf("press: %v %+v", r, b)
	}
	if r := c.AnswerCallback(ctx, "55"); r.Outcome != tg.OK {
		t.Fatalf("answer: %v", r)
	}
	if r := c.AnswerCallback(ctx, ""); r.Outcome != tg.BadAnswer {
		t.Fatalf("empty id: %v", r)
	}
	f.Queue(`[{"update_id":9,"callback_query":{"id":"","data":"/ping"}}]`)
	if _, r := c.GetUpdates(ctx, 0, time.Second); r.Outcome != tg.BadAnswer {
		t.Fatalf("press without id: %v", r)
	}
	methods, _ := f.Requests()
	if !slices.Contains(methods, "answerCallbackQuery") {
		t.Errorf("methods %v", methods)
	}
}

// SUPPORT: a copy button carries its copy text and no data; a button with both, with neither, or
// with a copy text over 256 characters never leaves.
func TestCopyButtons(t *testing.T) {
	f, c := fake(t)
	ctx := context.Background()
	if r := c.SendKeyboard(ctx, bottest.ChatA, "addr", Keyboard{{{Text: "Copy", Copy: &CopyText{Text: "bc1q"}}}}); r.Outcome != tg.OK {
		t.Fatalf("copy button: %v", r)
	}
	for _, bad := range []Button{{Text: "x", Data: "/x", Copy: &CopyText{Text: "a"}}, {Text: "x", Copy: &CopyText{}},
		{Text: "x", Copy: &CopyText{Text: strings.Repeat("ü", 257)}}} {
		if r := c.SendKeyboard(ctx, bottest.ChatA, "addr", Keyboard{{bad}}); r.Outcome != tg.BadAnswer {
			t.Errorf("%+v sent: %v", bad, r)
		}
	}
	if sent := f.Sent(); len(sent) != 1 || !slices.Equal(sent[0].Buttons, []string{"copy:bc1q"}) {
		t.Fatalf("sent %+v", sent)
	}
}

// sendPhoto uploads the image protected with its caption and buttons and gives the message id;
// deleteMessage names it; bad inputs never leave.
func TestPhotoAgainstFakeTelegram(t *testing.T) {
	f, c := fake(t)
	ctx := context.Background()
	png := []byte("\x89PNG fake")
	id, r := c.SendPhoto(ctx, bottest.ChatA, png, "scan me", Keyboard{{{Text: "Revoke", Data: "/vpn del tab"}}})
	if r.Outcome != tg.OK || id <= 0 {
		t.Fatalf("%v %d", r, id)
	}
	if r := c.DeleteMessage(ctx, bottest.ChatA, id); r.Outcome != tg.OK {
		t.Fatal(r)
	}
	s := f.Sent()
	if len(s) != 2 || string(s[0].Photo) != string(png) || !s[0].Protected || s[0].Text != "scan me" || s[0].Buttons[0] != "/vpn del tab" || s[1].Deleted != id {
		t.Fatalf("%+v", s)
	}
	for _, bad := range [][]byte{nil, make([]byte, maxPhoto+1)} {
		if _, r := c.SendPhoto(ctx, bottest.ChatA, bad, "x", nil); r.Outcome != tg.BadAnswer {
			t.Errorf("%d bytes sent", len(bad))
		}
	}
	if r := c.DeleteMessage(ctx, bottest.ChatA, 0); r.Outcome != tg.BadAnswer || len(f.Sent()) != 2 {
		t.Fatal("message 0 deleted")
	}
}
