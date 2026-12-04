package chat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"nmb/internal/bot"
	"nmb/internal/bot/bottest"
	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/bot/watch"
	"nmb/internal/botstat"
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
	if text := b.one("/reboot"); !strings.Contains(text, "Unknown command") {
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

// /status: the line, the last outage, the newest result; "--" for what was not measured.
func TestStatus(t *testing.T) {
	b := newBed(t, "en")
	start := now().Add(-time.Hour)
	b.n.snap = watch.Snapshot{Line: "down", ClockSynced: true, Current: &watch.Outage{Start: start},
		Last: &watch.Outage{Start: start.Add(-time.Hour), Duration: 90 * time.Second, Ended: true}, SpeedRunning: true}
	b.n.rows = []nmbdctl.SpeedRow{{ID: 1, TS: now().UnixMilli(), Status: "ok", Engine: "librespeed", DownBps: ptr(95_400_000)}}
	text := b.one("/status")
	for _, want := range []string{"Line: down since 2026-11-11 11:00", "Last outage: 2026-11-11 10:00, 1 min 30 s",
		"running now", "librespeed: 95.4 Mbit/s down, -- Mbit/s up, ping -- ms"} {
		if !strings.Contains(text, want) {
			t.Errorf("status lacks %q:\n%s", want, text)
		}
	}
	b.n.down = true
	if text := b.one("/status"); !strings.Contains(text, "nmbd does not answer") {
		t.Errorf("nmbd down: %q", text)
	}
	b.n.down = false
	b.n.snap = watch.Snapshot{Line: "up"}
	if text := b.one("/status"); !strings.Contains(text, "Line: up") || !strings.Contains(text, "not synchronised") {
		t.Errorf("unsynced: %q", text)
	}
}

// M-06 follow-up: /status shows an engine in a refusal pause with its end (UTC, HH:MM) and why;
// nothing when none is paused.
func TestStatusPausedEngine(t *testing.T) {
	b := newBed(t, "en")
	b.n.snap = watch.Snapshot{Line: "up", ClockSynced: true}
	if text := b.one("/status"); strings.Contains(text, "paused") {
		t.Fatalf("paused with none: %q", text)
	}
	until := time.Date(2026, 11, 11, 13, 7, 0, 0, time.UTC)
	b.n.paused = []nmbdctl.Paused{{Engine: "cloudflare", Reason: "server_refused", UntilMs: until.UnixMilli(), Until: until}}
	if text := b.one("/status"); !strings.Contains(text, "cloudflare: paused until 13:07 UTC (server refused)") {
		t.Fatalf("status: %q", text)
	}
}

// /results: the newest finished row per engine; a measured 0 is 0, not "--".
func TestResultsPerEngine(t *testing.T) {
	b := newBed(t, "en")
	if text := b.one("/results"); !strings.Contains(text, "no speed test result yet") {
		t.Fatalf("empty: %q", text)
	}
	ts := now().UnixMilli()
	b.n.rows = []nmbdctl.SpeedRow{
		{ID: 1, TS: ts, Status: "ok", Engine: "ookla", DownBps: ptr(1), UpBps: ptr(1)},
		{ID: 2, TS: ts, Status: "ok", Engine: "ookla", DownBps: ptr(250_000_000), UpBps: ptr(40_000_000), PingUs: ptr(0)},
		{ID: 3, TS: ts, Status: "skipped", Engine: "iperf3"},
		{ID: 4, TS: ts, Status: "error", Engine: "librespeed"},
	}
	text := b.one("/last")
	lines := strings.Split(text, "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[1], "librespeed: not completed") ||
		lines[2] != "ookla: 250 Mbit/s down, 40.0 Mbit/s up, ping 0.0 ms (2026-11-11 12:00)" {
		t.Fatalf("results:\n%s", text)
	}
	b.n.rows = append(b.n.rows, nmbdctl.SpeedRow{ID: 5, TS: ts, Status: "ok", Engine: "ookla", DownBps: ptr(10_000_000)})
	if text := b.one("/results"); !strings.Contains(text, "ookla: 10.0 Mbit/s") {
		t.Fatalf("new row not read:\n%s", text)
	}
}

func TestOutages(t *testing.T) {
	b := newBed(t, "en")
	if text := b.one("/outages"); !strings.Contains(text, "no outage recorded") {
		t.Fatalf("empty: %q", text)
	}
	ms := now().UnixMilli()
	for i := range 7 {
		b.n.outages = append(b.n.outages, nmbdctl.OutageRow{ID: int64(i + 1), StartTS: ms - int64(10-i)*3_600_000,
			EndTS: ms - int64(10-i)*3_600_000 + 5000, DurationMs: 5000, Cause: "all_targets_lost"})
	}
	b.n.outages[6].Clock = "unsynced"
	b.n.open = &nmbdctl.OutageRow{StartTS: ms - 60_000, Cause: "x<b>"}
	text := b.one("/outages")
	lines := strings.Split(text, "\n")
	if len(lines) != 1+1+outagesShown || lines[1] != "2026-11-11 11:59: still down" ||
		lines[2] != "--: 5 s (no test target answered)" || !strings.HasPrefix(lines[3], "2026-11-11 07:00: 5 s") || !strings.HasPrefix(lines[6], "2026-11-11 04:00") {
		t.Fatalf("outages:\n%s", text)
	}
}

// /test asks nmbd once, says the job, follows it and sends its rows; a second /test while it
// runs is refused; nmbd's refusal is said with its reason.
func TestSpeedTestFlow(t *testing.T) {
	b := newBed(t, "en")
	for _, bad := range []string{"/test ookla all", "/test ook-la", "/test " + strings.Repeat("a", 17)} {
		if text := b.one(bad); !strings.Contains(text, "one engine at most") || b.n.runs != 0 {
			t.Fatalf("%s: %q", bad, text)
		}
	}
	if text := b.one("/speedtest OOKLA"); !strings.Contains(text, "started (job 1)") || !slices.Equal(b.n.engines, []string{"ookla"}) {
		t.Fatalf("start: %q %v", text, b.n.engines)
	}
	if text := b.one("/test"); !strings.Contains(text, "still running") || b.n.runs != 1 {
		t.Fatalf("second: %q, runs %d", text, b.n.runs)
	}
	b.n.mu.Lock()
	b.n.jobs[1] = nmbdctl.Job{ID: 1, State: nmbdctl.JobDone, Outcome: "ok", Rows: []nmbdctl.JobRow{
		{Engine: "librespeed", Status: "ok", DownBps: ptr(100_000_000), UpBps: ptr(20_000_000)},
		{Engine: "ookla", Status: "error", ReasonCode: "server_busy"}}}
	b.n.mu.Unlock()
	b.drive()
	got := b.rec.take()
	if len(got) != 1 || !strings.Contains(got[0].Text, "job 1 finished") || !strings.Contains(got[0].Text, "librespeed: 100 Mbit/s down, 20.0 Mbit/s up") ||
		!strings.Contains(got[0].Text, "ookla: not completed (server_busy)") {
		t.Fatalf("result: %+v", got)
	}
	if !b.b.OwnResult("ok", ptr(100_000_000), ptr(20_000_000)) || b.b.OwnResult("ok", ptr(100_000_000), nil) {
		t.Error("the test's own rows are not remembered as they were")
	}
	b.clk.Advance(ownKeep)
	if b.b.OwnResult("ok", ptr(100_000_000), ptr(20_000_000)) {
		t.Error("an own row kept past ownKeep")
	}
	b.n.runErr = &nmbdctl.Refused{Reason: "not_configured"}
	if text := b.one("/test"); !strings.Contains(text, "refused (no speed test server is set)") {
		t.Fatalf("refused: %q", text)
	}
	b.n.runErr = &nmbdctl.Refused{Reason: "engine_missing"}
	if text := b.one("/test nope"); !strings.Contains(text, "refused (this engine is not on the box)") {
		t.Fatalf("engine missing: %q", text)
	}
	b.n.runErr = nmbdctl.ErrUnreachable
	if text := b.one("/test"); !strings.Contains(text, "nmbd does not answer") {
		t.Fatalf("unreachable: %q", text)
	}
}

// A job nmbd stops answering for is given up and said so.
func TestSpeedTestLost(t *testing.T) {
	b := newBed(t, "en")
	b.one("/test")
	b.n.mu.Lock()
	b.n.down = true
	b.n.mu.Unlock()
	b.drive()
	if got := b.rec.take(); len(got) != 1 || !strings.Contains(got[0].Text, "no word of job 1") {
		t.Fatalf("lost: %+v", got)
	}
}

// The daily summary counts the window's outages and tests and lists each engine.
func TestSummary(t *testing.T) {
	b := newBed(t, "en")
	ms := now().UnixMilli()
	b.n.outages = []nmbdctl.OutageRow{
		{ID: 1, StartTS: ms - 30*3_600_000, EndTS: ms - 30*3_600_000 + 1000, DurationMs: 1000},
		{ID: 2, StartTS: ms - 3_600_000, EndTS: ms - 3_600_000 + 60_000, DurationMs: 60_000},
	}
	b.n.open = &nmbdctl.OutageRow{StartTS: ms - 30_000}
	b.n.rows = []nmbdctl.SpeedRow{{ID: 1, TS: ms - 25*3_600_000, Status: "ok", Engine: "ookla"},
		{ID: 2, TS: ms - 3_600_000, Status: "ok", Engine: "ookla", DownBps: ptr(5_000_000)},
		{ID: 3, TS: ms - 1000, Status: "error", Engine: "librespeed"}}
	d, ok := b.b.Summary(context.Background(), now())
	if !ok {
		t.Fatal("no summary")
	}
	text := b.b.SummaryText(d, bottest.ChatA)
	for _, want := range []string{"Outages: 2, 1 min 30 s down in all", "Speed tests: 1 completed, 1 not completed", "ookla: 5.00 Mbit/s"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary lacks %q:\n%s", want, text)
		}
	}
	b.n.down = true
	if _, ok := b.b.Summary(context.Background(), now()); ok {
		t.Error("summary without nmbd")
	}
}

// Brief S-11 4.9: every language has every key of English with the same placeholders, every
// text is valid UTF-8 and short enough, and every language of the secret file has texts.
func TestTextsComplete(t *testing.T) {
	all, err := allTexts()
	if err != nil {
		t.Fatal(err)
	}
	en := all["en"]
	for _, lang := range secret.Languages() {
		x, ok := all[lang]
		if !ok {
			t.Errorf("no texts for %s", lang)
			continue
		}
		for k, v := range en {
			w, ok := x[k]
			if !ok || w == "" || !utf8.ValidString(w) {
				t.Errorf("%s lacks %s", lang, k)
				continue
			}
			if p, q := placeholders(v), placeholders(w); !slices.Equal(p, q) {
				t.Errorf("%s %s: placeholders %v, English %v", lang, k, q, p)
			}
		}
		if len(x) != len(en) {
			t.Errorf("%s has %d keys, English %d", lang, len(x), len(en))
		}
	}
	if len(all) != len(secret.Languages()) {
		t.Errorf("%d languages in the texts", len(all))
	}
}

func placeholders(s string) []string {
	var out []string
	for {
		i := strings.Index(s, "{")
		if i < 0 {
			break
		}
		j := strings.Index(s[i:], "}")
		if j < 0 {
			break
		}
		out = append(out, s[i:i+j+1])
		s = s[i+j+1:]
	}
	slices.Sort(out)
	return out
}

// Every command answers in every language without a placeholder left over.
func TestAnswersInEveryLanguage(t *testing.T) {
	for _, lang := range secret.Languages() {
		b := newBed(t, lang)
		b.n.rows = []nmbdctl.SpeedRow{{ID: 1, TS: now().UnixMilli(), Status: "ok", Engine: "ookla", DownBps: ptr(1e6)}}
		b.n.outages = []nmbdctl.OutageRow{{ID: 1, StartTS: 1, EndTS: 2, DurationMs: 1}}
		for _, c := range []string{"/help", "/status", "/results", "/outages", "/nope", "/test x y", "/ping", "/lang", "/lang xx", "/sla", "/mode auto", "/diag", "/dossier 2h"} {
			b.clk.Advance(commandRefill) // past the budget
			text := b.one(c)
			if strings.ContainsAny(text, "{}") {
				t.Errorf("%s %s: %q", lang, c, text)
			}
		}
		if lang != "en" && b.one("/help") == newBed(t, "en").one("/help") {
			t.Errorf("%s: help is English", lang)
		}
	}
}

func TestLanguageOf(t *testing.T) {
	for in, want := range map[string]string{"de": "de", "pt-BR": "pt_br", "pt-PT": "pt", "en-GB": "en", "xx": "en", "": "en", "zh-hans": "zh"} {
		if got := languageOf(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// The command table holds Python's daily commands.
func TestCommandTable(t *testing.T) {
	want := []string{"adblock", "ai", "audit", "backup", "diag", "donate", "dossier", "driver", "drivers", "duckdns", "dyndns", "heal", "help", "kill", "lang", "language", "last", "llm", "menu", "mode", "outages", "pihole", "ping", "pivpn", "ps", "purge", "repair", "report", "results", "sinkhole", "sla", "speed", "speedtest", "start", "status", "support", "tasks", "test", "top", "vpn", "wifi", "wireguard", "wlan"}
	if got := Commands(); !slices.Equal(got, want) {
		t.Fatalf("commands %v", got)
	}
}

// memLangs is a Languages in memory.
type memLangs struct {
	m    map[int64]string
	fail bool
}

func (l *memLangs) Get(chat int64) (string, bool) { v, ok := l.m[chat]; return v, ok }

func (l *memLangs) Set(chat int64, lang string) error {
	if l.fail {
		return io.ErrClosedPipe
	}
	l.m[chat] = lang
	return nil
}

// S-11h: /ping lists each target's last minute with Python's buttons; "--" never reads as 0.
func TestPing(t *testing.T) {
	b := newBed(t, "en")
	b.n.pingOK = true
	if text := b.one("/ping"); !strings.Contains(text, "no minute yet") {
		t.Fatalf("empty: %q", text)
	}
	b.rec.lastKeys()
	b.n.ping = []nmbdctl.PingRow{
		{Addr: netip.MustParseAddr("192.0.2.1"), Measured: true, Sent: 120, Lost: 6, AvgUs: ptr(12_345)},
		{Addr: netip.MustParseAddr("2001:db8::1"), Measured: true, Sent: 3, Lost: 3},
	}
	text := b.one("/ping")
	for _, want := range []string{"192.0.2.1: 12.3 ms, loss 5 %", "2001:db8::1: no answer, loss 100 %"} {
		if !strings.Contains(text, want) {
			t.Errorf("ping lacks %q:\n%s", want, text)
		}
	}
	kb := b.rec.lastKeys()
	if len(kb) != 2 || kb[0][0].Data != "/ping" || kb[0][1].Data != "/test" || kb[1][1].Data != "/menu" {
		t.Errorf("buttons %+v", kb)
	}
	b.n.pingOK = false
	if text := b.one("/ping"); !strings.Contains(text, "nmbd does not answer") {
		t.Errorf("nmbd down: %q", text)
	}
}

// S-11h: /lang shows the eleven languages; /lang <code> keeps the chat's language and every
// later answer to that chat is in it; another chat keeps the box's; a failed save is said.
func TestLanguagePerChat(t *testing.T) {
	b := newBed(t, "en")
	langs := &memLangs{m: map[int64]string{}}
	b.b.cfg.Languages = langs
	b.one("/lang")
	kb := b.rec.lastKeys()
	n := 0
	for _, row := range kb {
		for _, k := range row {
			n++
			if !strings.HasPrefix(k.Data, "/lang ") {
				t.Errorf("button %+v", k)
			}
		}
	}
	if n != len(secret.Languages()) {
		t.Fatalf("%d language buttons", n)
	}
	if text := b.one("/lang de"); !strings.Contains(text, "Sprache dieses Chats: Deutsch") || langs.m[bottest.ChatA] != "de" {
		t.Fatalf("set: %q %v", text, langs.m)
	}
	if kb := b.rec.lastKeys(); len(kb) == 0 || kb[0][0].Text != "Status" {
		t.Errorf("menu after the change: %+v", kb)
	}
	if text := b.one("/help"); !strings.Contains(text, "Befehle") {
		t.Errorf("help not in German: %q", text)
	}
	if b.b.tx(bottest.ChatB) != b.b.cfg.Texts {
		t.Error("another chat lost the box's language")
	}
	if text := b.one("/lang klingon"); !strings.Contains(text, "Unbekannte Sprache") {
		t.Errorf("bad code: %q", text)
	}
	langs.fail = true
	if text := b.one("/lang fr"); !strings.Contains(text, "nicht gespeichert") {
		t.Errorf("failed save: %q", text)
	}
}

// press is a button press of from in chat with data.
func press(chat, from int64, data string) tgapi.Update {
	return tgapi.Update{ID: 2, Callback: &tgapi.Callback{ID: "77", From: &tgapi.User{ID: from}, Data: data,
		Message: &tgapi.Message{ID: 9, Chat: tgapi.Chat{ID: chat, Type: "private"}}}}
}

// S-11h: a press is the owner's only in the owner's private chat and is answered; a stranger's
// or a group's press does nothing and gets no answer; a press of an old answer starts no test.
func TestButtons(t *testing.T) {
	b := newBed(t, "en")
	ctx := context.Background()
	b.one("/help")
	if kb := b.rec.lastKeys(); len(kb) != 3 {
		t.Fatalf("menu %+v", kb)
	}
	b.b.Handle(ctx, press(bottest.ChatA, bottest.ChatA, "/status"), now(), true)
	if got := b.rec.take(); len(got) != 1 || !strings.Contains(got[0].Text, "Line: up") || !slices.Equal(b.rec.answered, []string{"77"}) {
		t.Fatalf("owner press: %+v %v", got, b.rec.answered)
	}
	for name, u := range map[string]tgapi.Update{
		"stranger": press(bottest.ChatB, bottest.ChatB, "/test"),
		"other":    press(bottest.ChatA, bottest.ChatB, "/test"),
		"bot":      {ID: 3, Callback: &tgapi.Callback{ID: "1", From: &tgapi.User{ID: bottest.ChatA, IsBot: true}, Data: "/test", Message: &tgapi.Message{Chat: tgapi.Chat{ID: bottest.ChatA, Type: "private"}}}},
		"group":    {ID: 4, Callback: &tgapi.Callback{ID: "1", From: &tgapi.User{ID: bottest.ChatA}, Data: "/test", Message: &tgapi.Message{Chat: tgapi.Chat{ID: -5, Type: "group"}}}},
		"nomsg":    {ID: 5, Callback: &tgapi.Callback{ID: "1", From: &tgapi.User{ID: bottest.ChatA}, Data: "/test"}},
	} {
		b.b.Handle(ctx, u, now(), true)
		if got := b.rec.take(); len(got) != 0 || b.n.runs != 0 || len(b.rec.answered) != 1 {
			t.Errorf("%s: %+v, runs %d, answered %v", name, got, b.n.runs, b.rec.answered)
		}
	}
	b.b.Handle(ctx, press(bottest.ChatA, bottest.ChatA, "/test"), now(), false)
	if got := b.rec.take(); len(got) != 1 || !strings.Contains(got[0].Text, "age of this message is unknown") || b.n.runs != 0 {
		t.Fatalf("old press: %+v, runs %d", got, b.n.runs)
	}
}

type reportNmbd struct {
	Nmbd
	window, lang string
	err          error
}

func (r *reportNmbd) Report(_ context.Context, window, lang string) ([]byte, string, error) {
	r.window, r.lang = window, lang
	return []byte("<html>"), "nmb-dossier_x.html", r.err
}

type docSender struct {
	Sender
	texts []string
	name  string
}

func (d *docSender) SendMessage(_ context.Context, _ int64, text string) tg.Result {
	d.texts = append(d.texts, text)
	return tg.Result{Outcome: tg.OK}
}

func (d *docSender) SendDocument(_ context.Context, _ int64, name, _ string, _ []byte) tg.Result {
	d.name = name
	return tg.Result{Outcome: tg.OK}
}

// /report asks nmbd for the window in the chat's language and sends the file; a bad window is
// refused before nmbd is asked.
func TestReportCommand(t *testing.T) {
	x, err := LoadTexts("de", "box")
	if err != nil {
		t.Fatal(err)
	}
	n, s := &reportNmbd{}, &docSender{}
	b := &Bot{cfg: Config{Nmbd: n, Send: s, Texts: x}}
	b.cmdReport(context.Background(), 1, []string{"7D"}, true)
	if n.window != "7d" || n.lang != "de" || s.name != "nmb-dossier_x.html" {
		t.Fatalf("%+v %+v", n, s)
	}
	n2 := &reportNmbd{}
	b = &Bot{cfg: Config{Nmbd: n2, Send: s, Texts: x}}
	b.cmdReport(context.Background(), 1, []string{"2h"}, true)
	if n2.window != "" || s.texts[len(s.texts)-1] != x.fill("report_args") {
		t.Fatal("bad window not refused")
	}
}

// The daily report (package B11) asks nmbd for the window "day" and sends every chat the file;
// a failed dossier sends nothing and reports false.
func TestDailyReport(t *testing.T) {
	x, err := LoadTexts("en", "box")
	if err != nil {
		t.Fatal(err)
	}
	n, s := &reportNmbd{}, &docSender{}
	b := &Bot{cfg: Config{Nmbd: n, Send: s, Texts: x}}
	if !b.DailyReport(context.Background(), []int64{1, 2}, "2026-12-02") || n.window != "day" || s.name != "nmb-dossier_x.html" {
		t.Fatalf("%+v %+v", n, s)
	}
	if !strings.Contains(x.fill("report_daily_caption", "{date}", "2026-12-02"), "2026-12-02") {
		t.Fatal("caption without the day")
	}
	bad := &Bot{cfg: Config{Nmbd: &reportNmbd{err: errors.New("x")}, Send: &docSender{}, Texts: x}}
	if bad.DailyReport(context.Background(), []int64{1}, "2026-12-02") {
		t.Fatal("a failed dossier counted as sent")
	}
}

// BOTP slice 1: /sla explains the verdict with the report's thresholds; /dossier is /report;
// the commands without a native feature say so, take no argument as an order, and name only
// the table's command (never the text the person sent).
func TestParityMeasuring(t *testing.T) {
	b := newBed(t, "en")
	x, err := LoadTexts("en", "Box")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"/sla", "/mode auto", "/diag"} { // a stranger is only told its id
		b.b.Handle(context.Background(), msg(bottest.ChatB, c, time.Second), now(), true)
		for _, m := range b.rec.take() {
			if m.ChatID != bottest.ChatB || strings.Contains(m.Text, "99.8") || strings.Contains(m.Text, "not in this version") {
				t.Fatalf("stranger %s: %+v", c, m)
			}
		}
		b.clk.Advance(10 * time.Minute)
	}
	if text := b.one("/sla"); !strings.Contains(text, "99.8 %") || !strings.Contains(text, "2.5 %") || !strings.Contains(text, "60 %") {
		t.Errorf("sla: %q", text)
	}
	b.clk.Advance(commandRefill)
	if text := b.one("/dossier 2h"); text != x.fill("report_args") {
		t.Errorf("dossier: %q", text)
	}
	for _, c := range []string{"/ai", "/diag", "/llm", "/heal now", "/audit", "/repair", "/mode", "/mode standalone", "/MODE auto"} {
		b.clk.Advance(commandRefill)
		text := b.one(c)
		name := strings.ToLower(strings.TrimPrefix(strings.Fields(c)[0], "/"))
		if text != x.fill("not_yet", "{cmd}", name) {
			t.Errorf("%s: %q", c, text)
		}
	}
	if b.n.runs != 0 {
		t.Errorf("a refused command reached nmbd: %d runs", b.n.runs)
	}
}

// statNmbd is the fake nmbd with the status summaries (package BOTP slice 2).
type statNmbd struct {
	*fakeNmbd
	fail bool
	w    botstat.Wifi
	v    botstat.VPN
	a    botstat.Adblock
	d    botstat.Dyndns
	dr   botstat.Drivers
}

func (s *statNmbd) err() error {
	if s.fail {
		return nmbdctl.ErrUnreachable
	}
	return nil
}
func (s *statNmbd) Wifi(context.Context) (botstat.Wifi, error)       { return s.w, s.err() }
func (s *statNmbd) VPNStatus(context.Context) (botstat.VPN, error)   { return s.v, s.err() }
func (s *statNmbd) Adblock(context.Context) (botstat.Adblock, error) { return s.a, s.err() }
func (s *statNmbd) Dyndns(context.Context) (botstat.Dyndns, error)   { return s.d, s.err() }
func (s *statNmbd) Drivers(context.Context) (botstat.Drivers, error) { return s.dr, s.err() }

// statBed is a bed whose nmbd has the summaries.
func statBed(t *testing.T, lang string) (*bed, *statNmbd) {
	b := newBed(t, lang)
	s := &statNmbd{fakeNmbd: b.n, w: botstat.Wifi{State: "ok", Radios: 1, Station: "connected", FreqMHz: 5180},
		v: botstat.VPN{OpenVPN: botstat.Server{State: "running", Port: 1194, Peers: 2}}, a: botstat.Adblock{State: "on", Lists: 4},
		d: botstat.Dyndns{Enabled: true, Provider: "duckdns", Result: "nochange", LastTS: now().Unix()}, dr: botstat.Drivers{Known: true, MissingFirmware: 1, Unbound: 2}}
	b.b.cfg.Nmbd = s
	return b, s
}

// BOTP slice 2: /wifi, /adblock, /dyndns, /drivers and their Python names answer nmbd's
// summaries in words; nmbd silent: said so; a stranger gets none of it.
func TestNetStatus(t *testing.T) {
	b, s := statBed(t, "en")
	for c, want := range map[string]string{
		"/wifi": "Wi-Fi: working; radios: 1\nThe box's own connection: connected (5180 MHz)", "/wlan": "Wi-Fi: working",
		"/adblock": "Ad blocker: on; lists on: 4", "/pihole": "Ad blocker", "/sinkhole": "Ad blocker",
		"/dyndns": "DynDNS: on (duckdns); last update: address unchanged, " + stamp(now()), "/duckdns": "DynDNS: on",
		"/drivers": "missing firmware files: 1; devices without a driver: 2", "/driver": "Drivers:",
	} {
		b.clk.Advance(commandRefill)
		if text := b.one(c); !strings.Contains(text, want) {
			t.Errorf("%s: %q", c, text)
		}
	}
	s.d, s.dr, s.w = botstat.Dyndns{}, botstat.Drivers{}, botstat.Wifi{State: "unavailable"}
	for c, want := range map[string]string{"/dyndns": "DynDNS: off", "/drivers": "not there yet", "/wifi": "did not answer; radios: 0"} {
		b.clk.Advance(commandRefill)
		if text := b.one(c); !strings.Contains(text, want) {
			t.Errorf("%s: %q", c, text)
		}
	}
	s.fail = true
	for _, c := range []string{"/wifi", "/adblock", "/dyndns", "/drivers"} {
		b.clk.Advance(commandRefill)
		if text := b.one(c); text != b.b.tx(bottest.ChatA).fill("nmbd_unreachable") {
			t.Errorf("%s silent: %q", c, text)
		}
		b.b.Handle(context.Background(), msg(bottest.ChatB, c, time.Second), now(), true)
		for _, m := range b.rec.take() {
			if m.ChatID != bottest.ChatB || strings.Contains(m.Text, "Wi-Fi") || strings.Contains(m.Text, "DynDNS") {
				t.Fatalf("stranger %s: %+v", c, m)
			}
		}
	}
	plain := newBed(t, "en") // an nmbd link without the summaries
	if text := plain.one("/wifi"); !strings.Contains(text, plain.b.tx(bottest.ChatA).fill("nmbd_unreachable")) {
		t.Errorf("no summaries: %q", text)
	}
}

// Every language answers the summaries without a placeholder left or an English state word.
func TestNetStatusLanguages(t *testing.T) {
	for _, lang := range secret.Languages() {
		b, _ := statBed(t, lang)
		for _, c := range []string{"/wifi", "/adblock", "/dyndns", "/drivers"} {
			b.clk.Advance(commandRefill)
			text := b.one(c)
			if strings.ContainsAny(text, "{}") || (lang != "en" && (strings.Contains(text, "working") || strings.Contains(text, "unchanged"))) {
				t.Errorf("%s %s: %q", lang, c, text)
			}
		}
	}
}
