package bot

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
)

// leakIn fails the test when text holds the token, a part of it, or a chat id.
func leakIn(t *testing.T, what, text string) {
	t.Helper()
	if n := bottest.Leak(text); n != "" {
		t.Errorf("%s holds the token or a part of it:\n%s", what, strings.ReplaceAll(text, n, "<LEAK>"))
	}
	for _, id := range []string{"4242", "4243"} {
		if strings.Contains(text, id) {
			t.Errorf("%s holds the chat id %s:\n%s", what, id, text)
		}
	}
}

// B-R04, attack test 1: a whole scripted run (start, sends, 429, a TLS failure, 401, a panic in
// the sender, a stop): no byte the bot writes holds the token, its halves or a chat id; a
// description or a body of Telegram's is in none either.
func TestNoSecretAnywhere(t *testing.T) {
	d := newDaemonBed(t, confOn, twoChats())
	answers := []bottest.Reply{{}, {}, // the first outage to both chats
		{Status: 429, Body: bottest.ErrorBody(429, 5), Close: true},
		{}, {}, // the second outage, after the wait and the TLS failure
		{Status: 401, Body: `{"ok":false,"error_code":401,"description":"Unauthorized: token ` + bottest.Token() + ` revoked"}`}}
	d.f.Handler = func(bottest.Request) bottest.Reply {
		n := len(d.f.Requests()) - 1
		if n < len(answers) {
			return answers[n]
		}
		return bottest.Reply{}
	}
	d.launch()
	d.until("the first status call", func() bool { return d.nmbd.Calls() >= 1 })
	d.outage(1)
	d.until("the first outage at both chats", func() bool { return len(d.f.Requests()) >= 2 })
	d.outage(2)
	d.until("the 429", func() bool { return len(d.f.Requests()) >= 3 })
	d.dialSaid = tg.Untrusted // the connection was closed after the 429: the next request dials
	d.until("the untrusted certificate is said", func() bool { return strings.Contains(d.out.String(), `"state":"tls_untrusted"`) })
	d.dialSaid = ""
	d.until("the second outage at both chats", func() bool { return len(d.f.Requests()) >= 5 })
	d.outage(3)
	d.until("the 401 is said", func() bool { return strings.Contains(d.out.String(), `"state":"unauthorized"`) })
	d.stop <- syscall.SIGTERM
	if code := d.wait(); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	first := d.out.String()
	for _, want := range []string{`"event":"bot_start","values":{"chats":2}`, `"state":"rate_limited"`, `"event":"bot_sent","values":{"count":4}`,
		`"event":"bot_stop","values":{"sent":4,"waiting":1}`} {
		if !strings.Contains(first, want) {
			t.Errorf("the log lacks %s:\n%s", want, first)
		}
	}
	// a second run whose sender panics with the token in the panic's text
	d2 := newDaemonBed(t, confOn, twoChats())
	d2.f.Handler = func(bottest.Request) bottest.Reply {
		panic("request to /bot" + bottest.Token() + "/sendMessage for 4242 failed")
	}
	d2.launch()
	d2.until("the first status call", func() bool { return d2.nmbd.Calls() >= 1 })
	d2.outage(1)
	for range 60 {
		if len(d2.done) == 1 {
			break
		}
		d2.clk.Advance(TickPeriod)
		select {
		case d2.clk.ticks <- d2.clk.Wall():
		case code := <-d2.done:
			d2.done <- code
		}
	}
	if code := d2.wait(); code != ExitPanic {
		t.Fatalf("after a panic: exit %d", code)
	}
	if !strings.Contains(d2.out.String(), `"level":"error","comp":"bot","event":"bot_panic"`) {
		t.Errorf("no bot_panic line:\n%s", d2.out.String())
	}
	if _, open, _ := d2.f.Counts(); open != 0 {
		t.Error("the connection is open after the panic")
	}
	for what, text := range map[string]string{"stdout": first, "stderr": d.errOut.String(), "stdout after the panic": d2.out.String(), "stderr after the panic": d2.errOut.String()} {
		leakIn(t, what, text)
		if strings.Contains(text, "description") || strings.Contains(text, "Unauthorized") || strings.Contains(text, "revoked") || strings.Contains(text, "sendMessage") {
			t.Errorf("%s holds a text of Telegram's or of the panic:\n%s", what, text)
		}
	}
	for _, r := range d.f.Sends() {
		leakIn(t, "a message", r.Text)
	}
}

// Brief 5.3 point 5: SIGTERM cuts an open request and the daemon returns 0 without waiting for
// the request's own time limit; SIGINT does the same.
func TestStopCutsOpenRequest(t *testing.T) {
	for _, sig := range []os.Signal{syscall.SIGTERM, syscall.SIGINT} {
		d := newDaemonBed(t, confOn, twoChats())
		d.f.Handler = func(bottest.Request) bottest.Reply { return bottest.Reply{Hang: true} }
		d.launch()
		d.until("the first status call", func() bool { return d.nmbd.Calls() >= 1 })
		d.outage(1)
		hung := d.f.Hung()
		for waiting := true; waiting; {
			d.clk.Advance(TickPeriod)
			select {
			case d.clk.ticks <- d.clk.Wall():
			case <-hung: // the request waits for an answer that does not come
				waiting = false
			case <-d.hung.Done():
				t.Fatal("no request was made")
			}
		}
		d.stop <- sig // the clock does not move: the request's 10 s never pass
		if code := d.wait(); code != ExitOK {
			t.Fatalf("%v: exit %d", sig, code)
		}
		if _, open, _ := d.f.Counts(); open != 0 || !strings.Contains(d.out.String(), `"event":"bot_stop","values":{"sent":0,"waiting":1}`) {
			t.Errorf("%v: %d connections open; log:\n%s", sig, open, d.out.String())
		}
	}
}

// B-R09 (KF-0011): a new secret is used from the next start of the bot and not before; the old
// token is never used again after it.
func TestNewSecretNeedsRestartAndIsUsed(t *testing.T) {
	d := newDaemonBed(t, confOn, bottest.SecretFile("chat_ids = 4242"))
	d.launch()
	d.until("the first status call", func() bool { return d.nmbd.Calls() >= 1 })
	d.outage(1)
	d.until("a message with the first token", func() bool { return len(d.f.Requests()) >= 1 })
	// the owner stores a new secret while the bot runs
	out, errOut := &syncBuf{}, &syncBuf{}
	input := "token = " + bottest.OtherToken() + "\nchat_ids = 4243\n"
	if code := SetSecret(strings.NewReader(input), false, SecretPlace{Path: d.secret, Owner: me()}, out, errOut); code != ExitOK {
		t.Fatalf("set-secret: exit %d: %s", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "bot-secret: set\n") || bottest.Leak(out.String()+errOut.String()) != "" {
		t.Errorf("set-secret printed %q %q", out.String(), errOut.String())
	}
	d.outage(2)
	d.until("a second message", func() bool { return len(d.f.Requests()) >= 2 })
	for _, r := range d.f.Requests() {
		if !r.TokenOK || r.ChatID != bottest.ChatA {
			t.Errorf("the running bot took the new secret: %s to %d", r.Line, r.ChatID)
		}
	}
	d.stop <- syscall.SIGTERM
	if code := d.wait(); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	before := len(d.f.Requests())
	d.stop = make(chan os.Signal, 1)
	d.order, d.locked = nil, false
	d.launch()
	d.until("the baseline of the new start", func() bool { return d.nmbd.Calls() >= 1 && strings.Count(d.out.String(), `"event":"bot_start"`) == 2 })
	d.step()
	d.outage(3)
	d.until("a message after the restart", func() bool { return len(d.f.Requests()) > before })
	d.stop <- syscall.SIGTERM
	if code := d.wait(); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	for _, r := range d.f.Requests()[before:] {
		if !r.OtherTokenOK || r.TokenOK || r.ChatID != bottest.ChatB {
			t.Errorf("after the restart: %s to %d", r.Line, r.ChatID)
		}
	}
	leakIn(t, "the log", strings.ReplaceAll(d.out.String(), `"pid":4711`, ""))
}

// B-R26 (REQ-RE-0219): --check sends the fixed test text to each listed id and prints how many
// took it; a failure is named by its code.
func TestCheckSendsFixedText(t *testing.T) {
	d := newDaemonBed(t, "", twoChats()+"language = de\nname = Keller\n")
	if code := Check(d.start()); code != ExitOK || d.out.String() != "sent 2 of 2\n" || d.errOut.String() != "" {
		t.Fatalf("exit %d, %q %q", code, d.out.String(), d.errOut.String())
	}
	sends := d.f.Sends()
	want := "Keller: Testnachricht. Die Meldungen dieses Geräts kommen in diesem Chat an."
	if len(sends) != 2 || sends[0].Text != want || sends[1].Text != want || sends[0].ChatID != bottest.ChatA || sends[1].ChatID != bottest.ChatB {
		t.Errorf("sends %+v", sends)
	}
	if got := strings.Join(d.order, " "); got != "secret roots lock network" {
		t.Errorf("order %s", got)
	}
	if _, open, _ := d.f.Counts(); open != 0 || d.nmbd.Calls() != 0 {
		t.Error("--check left a connection open or asked nmbd")
	}
	cases := []struct {
		name     string
		plant    func(d *dbed)
		out, err string
	}{
		{"a chat that refuses", func(d *dbed) {
			d.f.Handler = func(r bottest.Request) bottest.Reply {
				if r.ChatID == bottest.ChatA {
					return bottest.Reply{Status: 403, Body: bottest.ErrorBody(403, 0)}
				}
				return bottest.Reply{}
			}
		}, "sent 1 of 2\n", "nmb-bot: check: chat_refused\n"},
		{"a wrong token", func(d *dbed) {
			d.f.Handler = func(bottest.Request) bottest.Reply {
				return bottest.Reply{Status: 401, Body: bottest.ErrorBody(401, 0)}
			}
		}, "sent 0 of 2\n", "nmb-bot: check: unauthorized\n"},
		{"no line", func(d *dbed) { d.dialSaid = tg.Offline }, "sent 0 of 2\n", "nmb-bot: check: offline\n"},
		{"an untrusted certificate", func(d *dbed) { d.dialSaid = tg.Untrusted }, "sent 0 of 2\n", "nmb-bot: check: tls_untrusted\n"},
		{"no lock", func(d *dbed) { d.lockErr = errPlanted }, "", "nmb-bot: check: refused: not_locked\n"},
		{"no chat ids", func(d *dbed) { d.write(d.secret, bottest.SecretFile(), 0o600) }, "", "nmb-bot: check: refused: no_chat_ids\n"},
		{"no secret", func(d *dbed) { _ = os.Remove(d.secret) }, "", "nmb-bot: check: refused: missing\n"},
	}
	for _, c := range cases {
		d := newDaemonBed(t, "", twoChats())
		c.plant(d)
		if code := Check(d.start()); code != ExitFailure || d.out.String() != c.out || d.errOut.String() != c.err {
			t.Errorf("%s: exit %d, %q %q", c.name, code, d.out.String(), d.errOut.String())
		}
		leakIn(t, c.name, d.out.String()+d.errOut.String())
	}
}

// pairAnswer is a getUpdates answer with people, a group, a bot and other kinds of update.
const pairAnswer = `{"ok":true,"result":[
 {"update_id":1,"message":{"date":1796039970,"text":"hello bot, my password is hunter2","chat":{"id":555001,"type":"private","first_name":"Anna"},"from":{"id":555001,"is_bot":false,"first_name":"Anna","username":"anna_example"}}},
 {"update_id":2,"message":{"date":1796039990,"text":"again","chat":{"id":555001,"type":"private"},"from":{"id":555001,"is_bot":false}}},
 {"update_id":3,"message":{"date":1796039000,"text":"/start","chat":{"id":4242,"type":"private"},"from":{"id":4242,"is_bot":false}}},
 {"update_id":4,"message":{"date":1796039990,"chat":{"id":-100777,"type":"group","title":"Family"},"from":{"id":555002,"is_bot":false}}},
 {"update_id":5,"message":{"date":1796039990,"chat":{"id":555003,"type":"private"},"from":{"id":555003,"is_bot":true}}},
 {"update_id":6,"message":{"date":1796039990,"chat":{"id":555004,"type":"private"},"from":{"id":555005,"is_bot":false}}},
 {"update_id":7,"message":{"date":1796039990,"chat":{"id":555006,"type":"private"}}},
 {"update_id":8,"edited_message":{"date":1796039990,"chat":{"id":555007,"type":"private"},"from":{"id":555007,"is_bot":false}}},
 {"update_id":9,"message":{"date":1700000000,"chat":{"id":555008,"type":"private"},"from":{"id":555008,"is_bot":false}}}
]}`

// B-R25 (TestPairPrintsIdsOnly, TestPairStoresNothing): --pair prints the id of each person who
// wrote to the bot in a private chat and how long ago, nothing of a text or a name, nothing of
// groups, bots and other updates; it confirms no update and changes no file.
func TestPairPrintsIdsOnly(t *testing.T) {
	d := newDaemonBed(t, "", bottest.SecretFile("chat_ids = 4242"))
	d.f.Handler = func(bottest.Request) bottest.Reply { return bottest.Reply{Body: pairAnswer} }
	before, err := os.ReadFile(d.secret)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(d.conf)
	if code := Pair(d.start()); code != ExitOK || d.errOut.String() != "" {
		t.Fatalf("exit %d: %q", code, d.errOut.String())
	}
	// the bed's clock is 2026-11-30 12:00:00 UTC = 1796040000
	want := "id 4242 seen 1000 s ago (listed)\nid 555001 seen 10 s ago\nid 555008\n"
	if d.out.String() != want {
		t.Errorf("printed %q, want %q", d.out.String(), want)
	}
	for _, text := range []string{"hunter2", "Anna", "anna_example", "Family", "hello", "555002", "555003", "555004", "555005", "555006", "555007", "100777"} {
		if strings.Contains(d.out.String(), text) {
			t.Errorf("printed %q", text)
		}
	}
	reqs := d.f.Requests()
	if len(reqs) != 1 || reqs[0].Method != "getUpdates" || reqs[0].Body["offset"] != nil || !reqs[0].TokenOK {
		t.Errorf("requests %+v", reqs)
	}
	after, _ := os.ReadFile(d.secret)
	now, _ := os.ReadDir(d.conf)
	if string(after) != string(before) || len(now) != len(entries) {
		t.Error("--pair changed a file")
	}
	if got := strings.Join(d.order, " "); got != "secret roots lock network" || d.nmbd.Calls() != 0 {
		t.Errorf("order %s, %d status calls", got, d.nmbd.Calls())
	}
	leakIn(t, "--pair", strings.ReplaceAll(d.out.String(), "id 4242 ", ""))

	// before the owner knows an id: the token alone is enough
	d = newDaemonBed(t, "", bottest.SecretFile())
	d.f.Handler = func(bottest.Request) bottest.Reply { return bottest.Reply{Body: `{"ok":true,"result":[]}`} }
	if code := Pair(d.start()); code != ExitOK || !strings.HasPrefix(d.out.String(), "no private message waits") {
		t.Errorf("no update: exit %d, %q", code, d.out.String())
	}
	d = newDaemonBed(t, "", bottest.SecretFile())
	d.f.Handler = func(bottest.Request) bottest.Reply {
		return bottest.Reply{Status: 401, Body: bottest.ErrorBody(401, 0)}
	}
	if code := Pair(d.start()); code != ExitFailure || d.errOut.String() != "nmb-bot: pair: refused: unauthorized\n" || d.out.String() != "" {
		t.Errorf("a wrong token: exit %d, %q %q", code, d.out.String(), d.errOut.String())
	}
	d = newDaemonBed(t, "", "")
	if code := Pair(d.start()); code != ExitFailure || d.errOut.String() != "nmb-bot: pair: refused: missing\n" {
		t.Errorf("no secret: exit %d, %q", code, d.errOut.String())
	}
}

// B-R03: --set-secret takes the lines from standard input only, never from a terminal, prints
// no byte of them, and --clear-secret removes the file.
func TestSetAndClearSecret(t *testing.T) {
	d := newDaemonBed(t, "", "")
	place := SecretPlace{Path: d.secret, Owner: me()}
	cases := map[string]string{
		"token = " + bottest.Token() + "\nchat_ids = x\n": "bad_chat_ids",
		"token = " + bottest.Token() + "x y\n":            "bad_token",
		"":                                                "no_token",
		bottest.Token():                                   "bad_line",
		strings.Repeat("a", secret.MaxBytes+10):           "oversized",
	}
	for input, reason := range cases {
		out, errOut := &syncBuf{}, &syncBuf{}
		if code := SetSecret(strings.NewReader(input), false, place, out, errOut); code != ExitFailure || out.String() != "" ||
			errOut.String() != "nmb-bot: set-secret: refused: "+reason+"\n" {
			t.Errorf("%s: exit %d, %q %q", reason, code, out.String(), strings.ReplaceAll(errOut.String(), bottest.Token(), "<token>"))
		}
		if _, err := os.Lstat(d.secret); err == nil {
			t.Errorf("%s: a file was written", reason)
		}
	}
	out, errOut := &syncBuf{}, &syncBuf{}
	if code := SetSecret(strings.NewReader(twoChats()), true, place, out, errOut); code != ExitFailure || errOut.String() != "nmb-bot: set-secret: refused: terminal\n" {
		t.Errorf("a terminal: exit %d, %q", code, errOut.String())
	}
	out, errOut = &syncBuf{}, &syncBuf{}
	if code := SetSecret(strings.NewReader(twoChats()), false, place, out, errOut); code != ExitOK || errOut.String() != "" {
		t.Fatalf("exit %d, %q", code, errOut.String())
	}
	leakIn(t, "set-secret", out.String())
	if s, why := secret.Read(d.secret, me()); why != "" || len(s.ChatIDs) != 2 {
		t.Errorf("the stored file: %q", why)
	}
	out, errOut = &syncBuf{}, &syncBuf{}
	if code := ClearSecret(place, out, errOut); code != ExitOK || out.String() != "bot-secret: cleared\n" {
		t.Errorf("clear: exit %d, %q %q", code, out.String(), errOut.String())
	}
	if _, why := secret.Read(d.secret, me()); why != secret.ReasonMissing {
		t.Errorf("after the clear: %q", why)
	}
	if code := ClearSecret(SecretPlace{Path: d.conf + "/none/bot-secret", Owner: me()}, out, errOut); code != ExitFailure {
		t.Errorf("clear in a folder that is not there: exit %d", code)
	}
}

// The log: a value that is no code is written as "invalid"; at most 30 lines in 60 s, the rest
// counted; an equal line within 60 s is counted, not written.
func TestLogLines(t *testing.T) {
	b := newBed(t)
	log := NewLogger(b.out, b.clk, 4711)
	log.Emit(LevelInfo, EventState, Code("state", "ok"))
	log.Emit(LevelInfo, EventState, Code("state", bottest.Token()), Code("reason", "Has Upper"), Code("x y", "new\nline"), Count("count", -3))
	want := `{"time":"2026-11-30T12:00:00Z","level":"info","comp":"bot","event":"bot_state","values":{"state":"ok"},"pid":4711,"seq":1}` + "\n" +
		`{"time":"2026-11-30T12:00:00Z","level":"info","comp":"bot","event":"bot_state","values":{"state":"invalid","reason":"invalid","invalid":"invalid","count":-3},"pid":4711,"seq":2}` + "\n"
	if b.out.String() != want {
		t.Fatalf("lines\n%s\nwant\n%s", b.out.String(), want)
	}
	for range 5 {
		log.Emit(LevelInfo, EventState, Code("state", bottest.Token()), Code("reason", "Has Upper"), Code("x y", "new\nline"), Count("count", -3))
	}
	log.Emit(LevelWarn, EventDropped, Count("count", 1))
	if lines := b.lines(EventDropped); len(lines) != 1 || !strings.HasSuffix(lines[0], `"seq":3,"repeats":5}`) {
		t.Errorf("repeats: %v", lines)
	}
	for i := range 40 {
		log.Emit(LevelInfo, EventSent, Count("count", int64(i)))
	}
	if n := strings.Count(b.out.String(), "\n"); n != 30 {
		t.Fatalf("%d lines in one minute", n)
	}
	b.clk.Advance(time.Minute)
	log.Emit(LevelInfo, EventStop)
	if lines := b.lines(EventStop); len(lines) != 1 || !strings.HasSuffix(lines[0], `"seq":31,"dropped":13}`) {
		t.Errorf("dropped: %v", lines)
	}
	var none *Logger
	none.Emit(LevelInfo, EventStop) // a nil logger writes nothing and does not panic
}
