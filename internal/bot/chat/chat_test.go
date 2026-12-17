//go:build !router

package chat

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/bottest"
	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/bot/watch"
	"nmb/internal/donate"
	"nmb/internal/testbed/host"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

// now is the tests' wall time: the fake Telegram's Date.
func now() time.Time { return bottest.APIDate() }

// fakeNmbd is a scripted nmbd.
type fakeNmbd struct {
	mu      sync.Mutex
	snap    watch.Snapshot
	snapOK  bool
	rows    []nmbdctl.SpeedRow
	outages []nmbdctl.OutageRow
	open    *nmbdctl.OutageRow
	runErr  error
	runs    int
	jobs    map[int64]nmbdctl.Job
	down    bool
	engines []string
	ping    []nmbdctl.PingRow
	pingOK  bool
	paused  []nmbdctl.Paused
}

func (f *fakeNmbd) Paused(context.Context) ([]nmbdctl.Paused, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, nmbdctl.ErrUnreachable
	}
	return f.paused, nil
}

func (f *fakeNmbd) Ping(context.Context) ([]nmbdctl.PingRow, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ping, f.pingOK && !f.down
}

func (f *fakeNmbd) Status(context.Context) (watch.Snapshot, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, f.snapOK && !f.down
}

func (f *fakeNmbd) Results(_ context.Context, after int64) ([]nmbdctl.SpeedRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, nmbdctl.ErrUnreachable
	}
	var out []nmbdctl.SpeedRow
	for _, r := range f.rows {
		if r.ID > after {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeNmbd) Outages(context.Context) ([]nmbdctl.OutageRow, *nmbdctl.OutageRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, nil, nmbdctl.ErrUnreachable
	}
	return f.outages, f.open, nil
}

func (f *fakeNmbd) Run(_ context.Context, engine string) (nmbdctl.Started, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs++
	f.engines = append(f.engines, engine)
	if f.runErr != nil {
		return nmbdctl.Started{}, f.runErr
	}
	return nmbdctl.Started{JobID: int64(f.runs)}, nil
}

func (f *fakeNmbd) Job(_ context.Context, id int64) (nmbdctl.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nmbdctl.Job{}, nmbdctl.ErrUnreachable
	}
	j, ok := f.jobs[id]
	if !ok {
		return nmbdctl.Job{ID: id, State: "running"}, nil
	}
	return j, nil
}

// recorder is the sender.
type recorder struct {
	mu       sync.Mutex
	sent     []bottest.Sent
	kbs      []tgapi.Keyboard
	answered []string
}

func (r *recorder) SendMessage(ctx context.Context, chat int64, text string) tg.Result {
	return r.SendKeyboard(ctx, chat, text, nil)
}

func (r *recorder) SendKeyboard(_ context.Context, chat int64, text string, kb tgapi.Keyboard) tg.Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, bottest.Sent{ChatID: chat, Text: text})
	r.kbs = append(r.kbs, kb)
	return tg.Result{Outcome: tg.OK}
}

func (r *recorder) AnswerCallback(_ context.Context, id string) tg.Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answered = append(r.answered, id)
	return tg.Result{Outcome: tg.OK}
}

// lastKeys is the keyboard of the last message, and forgets the keyboards.
func (r *recorder) lastKeys() tgapi.Keyboard {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.kbs) == 0 {
		return nil
	}
	kb := r.kbs[len(r.kbs)-1]
	r.kbs = nil
	return kb
}

func (r *recorder) take() []bottest.Sent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.sent
	r.sent = nil
	return out
}

type bed struct {
	t   *testing.T
	clk *tclock.FakeClock
	n   *fakeNmbd
	rec *recorder
	b   *Bot
	log *strings.Builder
}

func newBed(t *testing.T, language string) *bed {
	t.Helper()
	x, err := LoadTexts(language, "Box")
	if err != nil {
		t.Fatal(err)
	}
	clk := tclock.New(now(), nil)
	n := &fakeNmbd{snapOK: true, snap: watch.Snapshot{Line: "up", ClockSynced: true}, jobs: map[int64]nmbdctl.Job{}}
	rec := &recorder{}
	var log strings.Builder
	b := New(Config{Clock: clk, Nmbd: n, Send: rec, Texts: x, Name: "Box", Owners: []int64{bottest.ChatA},
		Log: bot.NewLogger(&syncWriter{w: &log}, clk, 1)})
	b.SetName("nmb_test_bot")
	b.SetClockSynced(true)
	return &bed{t: t, clk: clk, n: n, rec: rec, b: b, log: &log}
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// msg is a private message of chat with text, sent age before the Date header.
func msg(chat int64, text string, age time.Duration) tgapi.Update {
	return tgapi.Update{ID: 1, Message: &tgapi.Message{ID: 1, Date: now().Add(-age).Unix(), Chat: tgapi.Chat{ID: chat, Type: "private"},
		From: &tgapi.User{ID: chat}, Text: text}}
}

// say handles one owner command and gives the answers.
func (b *bed) say(text string) []bottest.Sent {
	b.b.Handle(context.Background(), msg(bottest.ChatA, text, time.Second), now(), true)
	return b.rec.take()
}

func (b *bed) one(text string) string {
	b.t.Helper()
	got := b.say(text)
	if len(got) != 1 || got[0].ChatID != bottest.ChatA {
		b.t.Fatalf("%s: answers %+v", text, got)
	}
	return got[0].Text
}

// drive advances the clock by jobPoll whenever the following of a job sleeps, until it ends.
func (b *bed) drive() {
	b.t.Helper()
	done := make(chan struct{})
	go func() { b.b.Wait(); close(done) }()
	for range 2 * jobSilentMost * int(jobWaitMost/jobPoll) {
		select {
		case <-done:
			return
		default:
		}
		if b.clk.BlockUntilWaiters(1, 200*time.Millisecond) == nil {
			b.clk.Advance(jobPoll)
		}
	}
	b.t.Fatal("the following of the job did not end")
}

func ptr(v int64) *int64 { return &v }

// REQ owner allow-list (brief S-11 4.4): only a listed person's private chat is the owner's.
func TestJudge(t *testing.T) {
	owner := []int64{bottest.ChatA}
	base := func() *tgapi.Message {
		return &tgapi.Message{Chat: tgapi.Chat{ID: bottest.ChatA, Type: "private"}, From: &tgapi.User{ID: bottest.ChatA}}
	}
	cases := map[string]struct {
		edit func(m *tgapi.Message)
		want Verdict
	}{
		"owner":            {func(*tgapi.Message) {}, Owner},
		"stranger":         {func(m *tgapi.Message) { m.Chat.ID, m.From.ID = bottest.ChatB, bottest.ChatB }, Stranger},
		"group of owner":   {func(m *tgapi.Message) { m.Chat.Type, m.Chat.ID = "group", -100 }, Ignore},
		"supergroup":       {func(m *tgapi.Message) { m.Chat.Type = "supergroup" }, Ignore},
		"channel":          {func(m *tgapi.Message) { m.Chat.Type = "channel" }, Ignore},
		"bot sender":       {func(m *tgapi.Message) { m.From.IsBot = true }, Ignore},
		"no sender":        {func(m *tgapi.Message) { m.From = nil }, Ignore},
		"chat is not from": {func(m *tgapi.Message) { m.From.ID = bottest.ChatB }, Ignore},
		"forwarded":        {func(m *tgapi.Message) { m.ForwardOrigin = json.RawMessage(`{}`) }, Ignore},
		"on behalf":        {func(m *tgapi.Message) { m.SenderChat = json.RawMessage(`{}`) }, Ignore},
		"via bot":          {func(m *tgapi.Message) { m.ViaBot = json.RawMessage(`{}`) }, Ignore},
	}
	for name, tc := range cases {
		m := base()
		tc.edit(m)
		if got := Judge(m, owner); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	if Judge(nil, owner) != Ignore || Judge(base(), nil) != Stranger {
		t.Error("nil message or empty list")
	}
}

// Nothing a non-owner writes runs a command; a stranger is told its id once in 10 minutes, in
// its language; a group gets nothing.
func TestStrangersAndGroups(t *testing.T) {
	b := newBed(t, "en")
	st := msg(bottest.ChatB, "/test", time.Second)
	st.Message.From.LanguageCode = "de"
	b.b.Handle(context.Background(), st, now(), true)
	got := b.rec.take()
	if len(got) != 1 || got[0].ChatID != bottest.ChatB || !strings.Contains(got[0].Text, "4243") || !strings.Contains(got[0].Text, "nicht freigegeben") {
		t.Fatalf("stranger: %+v", got)
	}
	b.b.Handle(context.Background(), st, now(), true)
	b.clk.Advance(9 * time.Minute)
	b.b.Handle(context.Background(), st, now(), true)
	if got := b.rec.take(); len(got) != 0 {
		t.Fatalf("told again within 10 minutes: %+v", got)
	}
	b.clk.Advance(time.Minute)
	b.b.Handle(context.Background(), st, now(), true)
	if got := b.rec.take(); len(got) != 1 {
		t.Fatalf("not told again after 10 minutes: %+v", got)
	}
	grp := msg(bottest.ChatA, "/test", time.Second)
	grp.Message.Chat = tgapi.Chat{ID: -100, Type: "group"}
	b.b.Handle(context.Background(), grp, now(), true)
	if got := b.rec.take(); len(got) != 0 || b.n.runs != 0 {
		t.Fatalf("group: %+v, runs %d", got, b.n.runs)
	}
	if strings.Contains(b.log.String(), "4243") {
		t.Error("a stranger's id is in the log")
	}
}

// Brief S-11 4.4 point 4, 4.5: commands, aliases, "@" of this bot only, limits.
func TestParse(t *testing.T) {
	ok := map[string]Command{
		"/status":              {Name: "status", Args: []string{}},
		"/STATUS@NMB_test_bot": {Name: "status", Args: []string{}},
		"/test  ookla":         {Name: "test", Args: []string{"ookla"}},
		"/results\n":           {Name: "results", Args: []string{}},
	}
	for text, want := range ok {
		got, good := Parse(text, "nmb_test_bot")
		if !good || got.Name != want.Name || len(got.Args) != len(want.Args) {
			t.Errorf("%q: %+v %v", text, got, good)
		}
	}
	for _, text := range []string{"status", "/status@other_bot", "/", "/9x", "/st-atus", "/a b c d e f g h i j",
		"/x " + strings.Repeat("a", 257), "/x\x01", "/x\x7f", string([]byte{'/', 0xff}), "/" + strings.Repeat("a", 33),
		"/x " + strings.Repeat("é", 4096)} {
		if c, good := Parse(text, "nmb_test_bot"); good {
			t.Errorf("%q taken: %+v", text, c)
		}
	}
}

// Brief S-11 4.3: a command older than 120 s is dropped; /test of unknown age is not run.
func TestAgeRule(t *testing.T) {
	b := newBed(t, "en")
	b.b.Handle(context.Background(), msg(bottest.ChatA, "/status", 121*time.Second), now(), true)
	if got := b.rec.take(); len(got) != 0 {
		t.Fatalf("stale command answered: %+v", got)
	}
	b.b.Handle(context.Background(), msg(bottest.ChatA, "/status", 119*time.Second), now(), true)
	if got := b.rec.take(); len(got) != 1 {
		t.Fatalf("fresh command: %+v", got)
	}
	b.b.SetClockSynced(false)
	b.b.Handle(context.Background(), msg(bottest.ChatA, "/test", time.Second), time.Time{}, true)
	got := b.rec.take()
	if len(got) != 1 || !strings.Contains(got[0].Text, "age of this message is unknown") || b.n.runs != 0 {
		t.Fatalf("unknown age: %+v, runs %d", got, b.n.runs)
	}
	b.b.Handle(context.Background(), msg(bottest.ChatA, "/status", 3*time.Hour), time.Time{}, true)
	if got := b.rec.take(); len(got) != 1 {
		t.Fatalf("read-only command of unknown age: %+v", got)
	}
}

// The incoming budget: 6 at once, then one per 10 s; the person is told once.
func TestCommandBudget(t *testing.T) {
	b := newBed(t, "en")
	for i := range commandBurst {
		if got := b.say("/help"); len(got) != 1 {
			t.Fatalf("command %d: %+v", i, got)
		}
	}
	got := b.say("/help")
	if len(got) != 1 || !strings.Contains(got[0].Text, "Too many commands") {
		t.Fatalf("over budget: %+v", got)
	}
	if got := b.say("/help"); len(got) != 0 {
		t.Fatalf("told twice: %+v", got)
	}
	b.clk.Advance(commandRefill)
	if got := b.say("/help"); len(got) != 1 || strings.Contains(got[0].Text, "Too many") {
		t.Fatalf("after refill: %+v", got)
	}
}

func TestHelpAndUnknown(t *testing.T) {
	b := newBed(t, "en")
	for _, c := range []string{"/help", "/start", "/menu"} {
		if text := b.one(c); !strings.Contains(text, "/status") || !strings.Contains(text, "/test") {
			t.Errorf("%s: %q", c, text)
		}
	}
	if text := b.one("/unknowncmd"); !strings.Contains(text, "Unknown command") {
		t.Errorf("unknown: %q", text)
	}
	if got := b.say("hello"); len(got) != 0 {
		t.Errorf("plain text answered: %+v", got)
	}
}

// SUPPORT: /donate and /support give the 4 addresses of internal/donate in the chat's language,
// each with a button that copies it; /help points to /donate.
func TestDonate(t *testing.T) {
	b := newBed(t, "de")
	if text := b.one("/help"); !strings.Contains(text, "Das Projekt unterstützen: /donate") {
		t.Errorf("help: %q", text)
	}
	b.rec.lastKeys()
	for _, c := range []string{"/donate", "/support"} {
		text := b.one(c)
		kb := b.rec.lastKeys()
		if !strings.Contains(text, "Das Projekt unterstützen") || len(kb) != len(donate.Addresses()) {
			t.Fatalf("%s: %q %d buttons", c, text, len(kb))
		}
		for i, a := range donate.Addresses() {
			if !strings.Contains(text, a.Network+"\n"+a.Address) || kb[i][0].Copy == nil || kb[i][0].Copy.Text != a.Address ||
				kb[i][0].Data != "" || !strings.HasPrefix(kb[i][0].Text, "Kopieren: ") {
				t.Errorf("%s: %s wrong: %+v", c, a.Key, kb[i])
			}
		}
	}
}
