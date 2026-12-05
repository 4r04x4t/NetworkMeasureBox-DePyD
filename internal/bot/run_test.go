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

// clean fails the test when an output of the bot holds the token, a chat id, or a text of
// Telegram's or of a panic.
func clean(t *testing.T, outputs map[string]string) {
	t.Helper()
	for what, text := range outputs {
		leakIn(t, what, text)
		for _, foreign := range []string{"description", "Unauthorized", "revoked", "sendMessage"} {
			if strings.Contains(text, foreign) {
				t.Errorf("%s holds a text of Telegram's or of the panic (%s):\n%s", what, foreign, text)
			}
		}
	}
}

// B-R04, attack test 1: a whole scripted run (start, sends, 429, a TLS failure, 401, a stop):
// no byte the bot writes holds the token, its halves or a chat id; a description or a body of
// Telegram's is in none either.
func TestNoSecretAnywhere(t *testing.T) {
	d := newDaemonBed(t, confOn, twoChats())
	answers := []bottest.Reply{{}, {}, // the first outage to both chats
		{Status: 429, Body: bottest.ErrorBody(429, 5), Close: true},
		{}, {}, // the second outage, after the wait and the TLS failure
		{Status: 401, Body: `{"ok":false,"error_code":401,"description":"Unauthorized: token ` + bottest.Token() + ` revoked"}`}}
	d.f.Handler = func(bottest.Request) bottest.Reply {
		if n := len(d.f.Requests()) - 1; n < len(answers) {
			return answers[n]
		}
		return bottest.Reply{}
	}
	logged := func(text string) func() bool {
		return func() bool { return strings.Contains(d.out.String(), text) }
	}
	requests := func(n int) func() bool { return func() bool { return len(d.f.Requests()) >= n } }
	d.launch()
	d.until("the first status call", func() bool { return d.nmbd.Calls() >= 1 })
	d.outage(1)
	d.until("the first outage at both chats", requests(2))
	d.outage(2)
	d.until("the 429", requests(3))
	d.dialSaid = tg.Untrusted // the connection was closed after the 429: the next request dials
	d.until("the untrusted certificate is said", logged(`"state":"tls_untrusted"`))
	d.dialSaid = ""
	d.until("the second outage at both chats", requests(5))
	d.outage(3)
	d.until("the 401 is said", logged(`"state":"unauthorized"`))
	d.stop <- syscall.SIGTERM
	if code := d.wait(); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{`"event":"bot_start","values":{"chats":2}`, `"state":"rate_limited"`, `"event":"bot_sent","values":{"count":4}`,
		`"event":"bot_stop","values":{"sent":4,"waiting":1}`} {
		if !logged(want)() {
			t.Errorf("the log lacks %s:\n%s", want, d.out.String())
		}
	}
	clean(t, map[string]string{"stdout": d.out.String(), "stderr": d.errOut.String()})
	for _, r := range d.f.Sends() {
		leakIn(t, "a message", r.Text)
	}
}

// B-R04, attack test 1 (the panic): a sender that panics with the token in the panic's text
// ends the bot with one bot_panic line and exit 70; the text is written nowhere.
func TestPanicInTheSenderShowsNoSecret(t *testing.T) {
	d := newDaemonBed(t, confOn, twoChats())
	d.f.Handler = func(bottest.Request) bottest.Reply {
		panic("request to /bot" + bottest.Token() + "/sendMessage for 4242 failed")
	}
	d.launch()
	d.until("the first status call", func() bool { return d.nmbd.Calls() >= 1 })
	d.outage(1)
	for range 60 { // the daemon ends by itself: its ticks are handed over until it has
		d.clk.Advance(TickPeriod)
		select {
		case d.clk.ticks <- d.clk.Wall():
			continue
		case code := <-d.done:
			d.done <- code
		}
		break
	}
	if code := d.wait(); code != ExitPanic {
		t.Fatalf("after a panic: exit %d", code)
	}
	if !strings.Contains(d.out.String(), `"level":"error","comp":"bot","event":"bot_panic"`) {
		t.Errorf("no bot_panic line:\n%s", d.out.String())
	}
	if _, open, _ := d.f.Counts(); open != 0 {
		t.Error("the connection is open after the panic")
	}
	clean(t, map[string]string{"stdout after the panic": d.out.String(), "stderr after the panic": d.errOut.String()})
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
// took it.
func TestCheckSendsFixedText(t *testing.T) {
	d := newDaemonBed(t, "", twoChats()+"language = de\nname = Keller\n")
	bottest.Equal(t, "exit", Check(d.start()), ExitOK)
	bottest.Equal(t, "stdout and stderr", []string{d.out.String(), d.errOut.String()}, []string{"sent 2 of 2\n", ""})
	want := "Keller: Testnachricht. Die Meldungen dieses Geräts kommen in diesem Chat an."
	var texts []string
	var chats []int64
	for _, r := range d.f.Sends() {
		texts, chats = append(texts, r.Text), append(chats, r.ChatID)
	}
	bottest.Equal(t, "the texts", texts, []string{want, want})
	bottest.Equal(t, "the chats", chats, []int64{bottest.ChatA, bottest.ChatB})
	bottest.Equal(t, "the start's order", strings.Join(d.order, " "), "secret roots lock network")
	_, open, _ := d.f.Counts()
	bottest.Equal(t, "open connections, status calls", []int{open, d.nmbd.Calls()}, []int{0, 0})
}

// B-R26: a --check that does not reach every id says how many it reached, names the failure
// by its code, and exits 1.
func TestCheckFailuresAreNamed(t *testing.T) {
	refuseA := func(r bottest.Request) bottest.Reply {
		if r.ChatID == bottest.ChatA {
			return bottest.Reply{Status: 403, Body: bottest.ErrorBody(403, 0)}
		}
		return bottest.Reply{}
	}
	wrongToken := func(bottest.Request) bottest.Reply {
		return bottest.Reply{Status: 401, Body: bottest.ErrorBody(401, 0)}
	}
	cases := []struct {
		name     string
		plant    func(d *dbed)
		out, err string
	}{
		{"a chat that refuses", func(d *dbed) { d.f.Handler = refuseA }, "sent 1 of 2\n", "nmb-bot: check: chat_refused\n"},
		{"a wrong token", func(d *dbed) { d.f.Handler = wrongToken }, "sent 0 of 2\n", "nmb-bot: check: unauthorized\n"},
		{"no line", func(d *dbed) { d.dialSaid = tg.Offline }, "sent 0 of 2\n", "nmb-bot: check: offline\n"},
		{"an untrusted certificate", func(d *dbed) { d.dialSaid = tg.Untrusted }, "sent 0 of 2\n", "nmb-bot: check: tls_untrusted\n"},
		{"no lock", func(d *dbed) { d.lockErr = errPlanted }, "", "nmb-bot: check: refused: not_locked\n"},
		{"no chat ids", func(d *dbed) { d.write(d.secret, bottest.SecretFile(), 0o600) }, "", "nmb-bot: check: refused: no_chat_ids\n"},
		{"no secret", func(d *dbed) { _ = os.Remove(d.secret) }, "", "nmb-bot: check: refused: missing\n"},
	}
	for _, c := range cases {
		d := newDaemonBed(t, "", twoChats())
		c.plant(d)
		bottest.Equal(t, c.name+": exit", Check(d.start()), ExitFailure)
		bottest.Equal(t, c.name+": stdout and stderr", []string{d.out.String(), d.errOut.String()}, []string{c.out, c.err})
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

// pairBed is a bed whose Telegram answers getUpdates with body.
func pairBed(t *testing.T, secretText, body string) *dbed {
	d := newDaemonBed(t, "", secretText)
	d.f.Handler = func(bottest.Request) bottest.Reply { return bottest.Reply{Body: body} }
	return d
}

// B-R25: --pair prints the id of each person who wrote to the bot in a private chat and how
// long ago, nothing of a text or a name, nothing of groups, bots and other updates.
func TestPairPrintsIdsOnly(t *testing.T) {
	d := pairBed(t, bottest.SecretFile("chat_ids = 4242"), pairAnswer)
	bottest.Equal(t, "exit", Pair(d.start()), ExitOK)
	// the bed's clock is 2026-11-30 12:00:00 UTC = 1796040000
	bottest.Equal(t, "stdout", d.out.String(), "id 4242 seen 1000 s ago (listed)\nid 555001 seen 10 s ago\nid 555008\n")
	bottest.Equal(t, "stderr", d.errOut.String(), "")
	for _, text := range []string{"hunter2", "Anna", "anna_example", "Family", "hello", "555002", "555003", "555004", "555005", "555006", "555007", "100777"} {
		if strings.Contains(d.out.String(), text) {
			t.Errorf("printed %q", text)
		}
	}
	leakIn(t, "--pair", strings.ReplaceAll(d.out.String(), "id 4242 ", ""))
	// before the owner knows an id: the token alone is enough
	d = pairBed(t, bottest.SecretFile(), `{"ok":true,"result":[]}`)
	bottest.Equal(t, "exit without an update", Pair(d.start()), ExitOK)
	bottest.Equal(t, "the hint", strings.HasPrefix(d.out.String(), "no private message waits"), true)
}

// B-R25: --pair asks once, without an offset (so no update is confirmed or lost), locks itself
// down first, asks nmbd nothing and changes no file.
func TestPairStoresNothing(t *testing.T) {
	d := pairBed(t, bottest.SecretFile("chat_ids = 4242"), pairAnswer)
	before, err := os.ReadFile(d.secret)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(d.conf)
	bottest.Equal(t, "exit", Pair(d.start()), ExitOK)
	reqs := d.f.Requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	bottest.Equal(t, "the method", reqs[0].Method, "getUpdates")
	bottest.Equal(t, "no offset, the stored token", []any{reqs[0].Body["offset"], reqs[0].TokenOK}, []any{nil, true})
	after, _ := os.ReadFile(d.secret)
	now, _ := os.ReadDir(d.conf)
	bottest.Equal(t, "the secret file", string(after), string(before))
	bottest.Equal(t, "the folder's entries", len(now), len(entries))
	bottest.Equal(t, "the start's order", strings.Join(d.order, " "), "secret roots lock network")
	bottest.Equal(t, "status calls", d.nmbd.Calls(), 0)
}

// B-R25: a --pair that Telegram refuses, or without a stored token, prints a reason code.
func TestPairRefusals(t *testing.T) {
	d := newDaemonBed(t, "", bottest.SecretFile())
	d.f.Handler = func(bottest.Request) bottest.Reply {
		return bottest.Reply{Status: 401, Body: bottest.ErrorBody(401, 0)}
	}
	bottest.Equal(t, "a wrong token: exit", Pair(d.start()), ExitFailure)
	bottest.Equal(t, "a wrong token: output", []string{d.out.String(), d.errOut.String()}, []string{"", "nmb-bot: pair: refused: unauthorized\n"})
	d = newDaemonBed(t, "", "")
	bottest.Equal(t, "no secret: exit", Pair(d.start()), ExitFailure)
	bottest.Equal(t, "no secret: stderr", d.errOut.String(), "nmb-bot: pair: refused: missing\n")
}

// B-R03: --set-secret refuses what is not a secret file's text, and a terminal, with a reason
// code; it writes no file and prints no byte of the input.
func TestSetSecretRefusals(t *testing.T) {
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
		bottest.Equal(t, reason+": exit", SetSecret(strings.NewReader(input), false, place, out, errOut), ExitFailure)
		bottest.Equal(t, reason+": output", []string{out.String(), errOut.String()}, []string{"", "nmb-bot: set-secret: refused: " + reason + "\n"})
		if _, err := os.Lstat(d.secret); err == nil {
			t.Errorf("%s: a file was written", reason)
		}
	}
	out, errOut := &syncBuf{}, &syncBuf{}
	bottest.Equal(t, "a terminal: exit", SetSecret(strings.NewReader(twoChats()), true, place, out, errOut), ExitFailure)
	bottest.Equal(t, "a terminal: stderr", errOut.String(), "nmb-bot: set-secret: refused: terminal\n")
}

// B-R03: --set-secret stores the lines of standard input and prints no byte of them;
// --clear-secret removes the file.
func TestSetAndClearSecret(t *testing.T) {
	d := newDaemonBed(t, "", "")
	place := SecretPlace{Path: d.secret, Owner: me()}
	out, errOut := &syncBuf{}, &syncBuf{}
	bottest.Equal(t, "set: exit", SetSecret(strings.NewReader(twoChats()), false, place, out, errOut), ExitOK)
	bottest.Equal(t, "set: stderr", errOut.String(), "")
	leakIn(t, "set-secret", out.String())
	s, why := secret.Read(d.secret, me())
	bottest.Equal(t, "the stored file", []any{why, len(s.ChatIDs)}, []any{secret.Reason(""), 2})
	out, errOut = &syncBuf{}, &syncBuf{}
	bottest.Equal(t, "clear: exit", ClearSecret(place, out, errOut), ExitOK)
	bottest.Equal(t, "clear: stdout", out.String(), "bot-secret: cleared\n")
	_, why = secret.Read(d.secret, me())
	bottest.Equal(t, "after the clear", why, secret.ReasonMissing)
	bottest.Equal(t, "clear in a folder that is not there", ClearSecret(SecretPlace{Path: d.conf + "/none/bot-secret", Owner: me()}, out, errOut), ExitFailure)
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
