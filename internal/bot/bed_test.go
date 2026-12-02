package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/msg"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/watch"
	"nmb/internal/testbed/host"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

const hangLimit = 30 * time.Second

var start = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// syncBuf is a buffer two goroutines may use.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// rec is a status record's details.
type rec map[string]any

// idle is an idle nmbd with a set clock and the line up.
func idle() rec {
	return rec{"pid": 100, "starts": 3, "line": "up", "clock_synced": true, "speed_state": "idle"}
}

// stampOf is nmbd's start text of the outage that began n minutes after the bed's start.
func stampOf(n int) string {
	return start.Add(time.Duration(n) * time.Minute).Format(time.RFC3339)
}

func openOutage(n int) string {
	return stampOf(n) + " all_targets_lost lost_timeout 30 lost_unsendable 0"
}

func endedOutage(n int, d time.Duration) string {
	return fmt.Sprintf("%s %d ms all_targets_lost", stampOf(n), d.Milliseconds())
}

// bed is an engine on a fake clock, a scripted status record and a fake Telegram. Nothing in
// it runs on another goroutine: Tick asks, sends and returns.
type bed struct {
	t      *testing.T
	clk    *tclock.FakeClock
	f      *bottest.FakeTelegram
	client *tg.Client
	e      *Engine
	out    *syncBuf
	rec    rec  // the record nmbd answers with
	noRec  bool // nmbd does not answer
	polls  []time.Duration
	freed  int
	dials  int             // every call of the dial function
	sentAt []time.Duration // the clock's time of every request the fake read
	// dialSaid, when set, is what the dial function answers instead of a connection.
	dialSaid tg.Outcome
}

func newBed(t *testing.T, chats ...int64) *bed {
	t.Helper()
	b := &bed{t: t, clk: tclock.New(start, nil), f: &bottest.FakeTelegram{}, out: &syncBuf{}, rec: idle()}
	if len(chats) == 0 {
		chats = []int64{bottest.ChatA}
	}
	b.reply(bottest.Reply{})
	tok, ok := secret.NewToken([]byte(bottest.Token()))
	if !ok {
		t.Fatal("the fake token has not the token's form")
	}
	b.client = tg.New(b.clk, b.dial, tok)
	texts, err := msg.Load("en", "NMB")
	if err != nil {
		t.Fatal(err)
	}
	b.e = NewEngine(b.config(texts, chats))
	return b
}

func (b *bed) config(texts *msg.Texts, chats []int64) Config {
	return Config{Clock: b.clk, Status: b.status, Sender: b.client, Texts: texts, Chats: chats, NotifySpeed: secret.NotifyAll,
		Log: NewLogger(b.out, b.clk, 4711), FreeMemory: func() { b.freed++ }}
}

func (b *bed) dial(ctx context.Context) (net.Conn, tg.Outcome) {
	b.dials++
	if b.dialSaid != "" {
		return nil, b.dialSaid
	}
	conn, err := b.f.Dial(ctx)
	if err != nil {
		return nil, tg.Offline
	}
	return conn, tg.OK
}

// status is nmbd's answer: the bed's record, parsed as the link parses it.
func (b *bed) status(context.Context) (watch.Snapshot, bool) {
	b.polls = append(b.polls, b.since())
	if b.noRec {
		return watch.Snapshot{}, false
	}
	raw, err := json.Marshal(b.rec)
	if err != nil {
		b.t.Fatal(err)
	}
	return watch.Parse(raw)
}

// since is the clock's time since the bed's start.
func (b *bed) since() time.Duration { return b.clk.Wall().Sub(start) }

// reply makes the fake answer every request with r, and notes when each request came.
func (b *bed) reply(r bottest.Reply) {
	b.handle(func(bottest.Request) bottest.Reply { return r })
}

func (b *bed) handle(h func(bottest.Request) bottest.Reply) {
	b.f.Handler = func(req bottest.Request) bottest.Reply {
		b.sentAt = append(b.sentAt, b.since())
		return h(req)
	}
}

// run ticks once a second for d of the clock's time.
func (b *bed) run(d time.Duration) {
	for end := b.since() + d; b.since() < end; b.clk.Advance(TickPeriod) {
		b.e.Tick(context.Background())
	}
}

// set changes members of the record (nil removes one).
func (b *bed) set(kv ...any) {
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] == nil {
			delete(b.rec, kv[i].(string))
			continue
		}
		b.rec[kv[i].(string)] = kv[i+1]
	}
}

// texts are the texts of the messages the fake took, in order.
func (b *bed) texts() []string {
	var out []string
	for _, r := range b.f.Sends() {
		out = append(out, r.Text)
	}
	return out
}

// lines are the log lines whose event is event.
func (b *bed) lines(event string) []string {
	var out []string
	for _, l := range strings.Split(b.out.String(), "\n") {
		if strings.Contains(l, `"event":"`+event+`"`) {
			out = append(out, l)
		}
	}
	return out
}

// states are the state codes of the bot_state lines, in order.
func (b *bed) states() string {
	var out []string
	for _, l := range b.lines(EventState) {
		_, after, _ := strings.Cut(l, `"state":"`)
		code, _, _ := strings.Cut(after, `"`)
		out = append(out, code)
	}
	return strings.Join(out, " ")
}

// gaps are the times between the requests the fake read.
func (b *bed) gaps() []time.Duration {
	var out []time.Duration
	for i := 1; i < len(b.sentAt); i++ {
		out = append(out, b.sentAt[i]-b.sentAt[i-1])
	}
	return out
}

var errPlanted = errors.New("planted")
