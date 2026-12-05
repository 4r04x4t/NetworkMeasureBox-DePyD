//go:build !router

// Package chat is the command side of the general build's Telegram bot (package S-11g; brief
// S-11 4.3 to 4.6, 4.9, 4.11, the read-only commands of 4.13 and /test): it judges each
// message (owner, stranger or nothing), parses it, keeps each chat's command budget and the
// age rule, and answers from nmbd's interfaces. It measures nothing, stores nothing and
// changes no setting; the one action, /test, asks nmbd's runner for a person's run.
//
// Every text of an answer is a text of texts.json filled with values this package formatted
// itself (numbers, times, codes through the tables); no text a stranger or nmbd wrote is sent.
package chat

import (
	"context"
	"slices"
	"sync"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/bot/watch"
	"nmb/internal/clock"
)

// Nmbd is the bot's link to nmbd (nmbdctl.Link; the tests' fake).
type Nmbd interface {
	Status(ctx context.Context) (watch.Snapshot, bool)
	Results(ctx context.Context, after int64) ([]nmbdctl.SpeedRow, error)
	Outages(ctx context.Context) ([]nmbdctl.OutageRow, *nmbdctl.OutageRow, error)
	Run(ctx context.Context, engine string) (nmbdctl.Started, error)
	Job(ctx context.Context, id int64) (nmbdctl.Job, error)
	Ping(ctx context.Context) ([]nmbdctl.PingRow, bool)
	// Paused is the engines in a refusal pause (speed.paused).
	Paused(ctx context.Context) ([]nmbdctl.Paused, error)
}

// Sender sends one text to one chat (the paced Telegram client), with inline buttons when
// asked, and ends a button's waiting mark.
type Sender interface {
	SendMessage(ctx context.Context, chatID int64, text string) tg.Result
	SendKeyboard(ctx context.Context, chatID int64, text string, kb tgapi.Keyboard) tg.Result
	AnswerCallback(ctx context.Context, id string) tg.Result
}

// Languages keeps each listed chat's own language (package S-11h; general.LangFile). Get is
// false for a chat that chose none: the box's language applies.
type Languages interface {
	Get(chat int64) (string, bool)
	Set(chat int64, language string) error
}

// Config is everything the bot uses.
type Config struct {
	Clock clock.Clock
	Nmbd  Nmbd
	Send  Sender
	// Texts are the box's language; Name is what messages call the box (for strangers' texts).
	Texts *Texts
	Name  string
	// Languages holds the chats' own languages; nil: every chat has the box's.
	Languages Languages
	// Owners are the listed private chats.
	Owners []int64
	Log    *bot.Logger
	// VPN is nmb-wg (nil: /vpn says it is not there); Photos sends the QR image.
	VPN    VPN
	Photos Photos
}

// The age rule and the following of a test (brief S-11 4.3, 4.6, 4.11).
const (
	// MaxAge: a message older than this is dropped.
	MaxAge = 120 * time.Second
	// jobPoll and jobWaitMost: a job is asked for every jobPoll, at most jobWaitMost (the
	// runner's 600 s lock wait and 1,800 s run, and some more).
	jobPoll     = 5 * time.Second
	jobWaitMost = 45 * time.Minute
	// jobSilentMost: this many failed questions in a row end the following.
	jobSilentMost = 12
	// ownKeep is how long a finished test of the bot is remembered, so that its result is not
	// told twice (once by the command, once by the alert engine).
	ownKeep = 10 * time.Minute
	// maxOwn bounds the remembered rows.
	maxOwn = 16
)

// Log events of this package (codes and counts only).
const (
	EventCommand  = "bot_command"
	EventStale    = "bot_stale_message"
	EventStranger = "bot_stranger"
	EventBudget   = "bot_command_budget"
)

// Bot is the command side's state. Handle may be called from one goroutine at a time; the
// following of a test runs in its own goroutine (Wait waits for it).
type Bot struct {
	cfg  Config
	hist history

	mu        sync.Mutex
	strangers strangers
	budgets   map[int64]*budget
	job       int64 // the bot's running test job; 0: none
	own       []ownRow
	texts     map[string]*Texts
	synced    bool // the last status record said the clock is synchronised
	name      string
	pending   map[string]pending // /vpn add confirmations (in memory only)
	follow    sync.WaitGroup
}

// New makes the bot.
func New(cfg Config) *Bot {
	return &Bot{cfg: cfg, budgets: map[int64]*budget{}, texts: map[string]*Texts{}}
}

// tx is the texts of the chat's own language, else the box's.
func (b *Bot) tx(chat int64) *Texts {
	if b.cfg.Languages == nil {
		return b.cfg.Texts
	}
	lang, ok := b.cfg.Languages.Get(chat)
	if !ok {
		return b.cfg.Texts
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if x := b.texts[lang]; x != nil {
		return x
	}
	x, err := LoadTexts(lang, b.cfg.Name)
	if err != nil {
		return b.cfg.Texts
	}
	b.texts[lang] = x
	return x
}

// ownRow is one row of a finished test of the bot.
type ownRow struct {
	at       clock.Mono
	status   string
	down, up *int64
}

// TestActive reports whether a test started from a chat is waiting or running.
func (b *Bot) TestActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.job != 0
}

// OwnResult reports whether a result of this status and these rates is a row of a test the bot started and
// told in the last ownKeep.
func (b *Bot) OwnResult(status string, down, up *int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.cfg.Clock.Mono()
	for _, r := range b.own {
		if now.Sub(r.at) < ownKeep && r.status == status && sameRate(r.down, down) && sameRate(r.up, up) {
			return true
		}
	}
	return false
}

func sameRate(a, b *int64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// remember notes the rows of a finished test of the bot.
func (b *Bot) remember(rows []nmbdctl.JobRow) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.cfg.Clock.Mono()
	for _, r := range rows {
		b.own = append(b.own, ownRow{at: now, status: r.Status, down: r.DownBps, up: r.UpBps})
	}
	if len(b.own) > maxOwn {
		b.own = slices.Clone(b.own[len(b.own)-maxOwn:])
	}
}

// SetClockSynced notes what nmbd's last record said of the clock (the alert loop reads it).
func (b *Bot) SetClockSynced(v bool) {
	b.mu.Lock()
	b.synced = v
	b.mu.Unlock()
}

// ClockSynced is what nmbd's last record said of the clock.
func (b *Bot) ClockSynced() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.synced
}

// Wait waits for a test that is being followed (its context ends it).
func (b *Bot) Wait() { b.follow.Wait() }

// Handle judges and answers one update; date is the Date header of the answer that brought it
// (zero: none); fresh is false for the first answer after the bot's start or after a failed
// poll, which may hold presses of long ago (a press carries no time of its own).
func (b *Bot) Handle(ctx context.Context, u tgapi.Update, date time.Time, fresh bool) {
	if u.Callback != nil {
		b.press(ctx, u.Callback, fresh)
		return
	}
	m := u.Message
	switch Judge(m, b.cfg.Owners) {
	case Stranger:
		b.stranger(ctx, m)
		return
	case Ignore:
		return
	}
	cmd, ok := Parse(m.Text, b.botName())
	if !ok {
		if len(m.Text) > 0 && m.Text[0] == '/' {
			b.reply(ctx, m.Chat.ID, b.tx(m.Chat.ID).fill("unknown_cmd"))
		}
		return
	}
	age, known := b.age(m.Date, date)
	if known && age > MaxAge {
		b.cfg.Log.Emit(bot.LevelInfo, EventStale, bot.Count("age_s", int64(age/time.Second)))
		return
	}
	if !b.allow(ctx, m.Chat.ID) {
		return
	}
	b.cfg.Log.Emit(bot.LevelInfo, EventCommand, bot.Code("command", cmd.Name))
	b.dispatch(ctx, m.Chat.ID, cmd, known)
}

// press answers a button: only an owner's, in the owner's private chat (the same check as a
// message's); its data is a command text of the bot's own. Nothing is said to anyone else.
// The age of a press is known only when it came in a fresh answer.
func (b *Bot) press(ctx context.Context, c *tgapi.Callback, fresh bool) {
	if c.Message == nil || c.From == nil {
		return
	}
	m := &tgapi.Message{Chat: c.Message.Chat, From: c.From, Text: c.Data}
	if Judge(m, b.cfg.Owners) != Owner {
		return
	}
	_ = b.cfg.Send.AnswerCallback(ctx, c.ID)
	cmd, ok := Parse(c.Data, b.botName())
	if !ok || !b.allow(ctx, m.Chat.ID) {
		return
	}
	b.cfg.Log.Emit(bot.LevelInfo, EventCommand, bot.Code("command", cmd.Name))
	b.dispatch(ctx, m.Chat.ID, cmd, fresh)
}

// SetName notes the bot's username from getMe: "/cmd@name" is taken for this name only.
func (b *Bot) SetName(name string) {
	b.mu.Lock()
	b.name = name
	b.mu.Unlock()
}

func (b *Bot) botName() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.name
}

// age is the message's age by Telegram's clock (the answer's Date header), else by the box's
// clock when nmbd says it is synchronised; known is false otherwise.
func (b *Bot) age(sent int64, date time.Time) (time.Duration, bool) {
	ref := date
	if ref.IsZero() {
		b.mu.Lock()
		synced := b.synced
		b.mu.Unlock()
		if !synced {
			return 0, false
		}
		ref = b.cfg.Clock.Wall()
	}
	if sent <= 0 {
		return 0, false
	}
	return max(ref.Sub(time.Unix(sent, 0)), 0), true
}

// allow takes one command from the chat's budget; an empty budget is said once.
func (b *Bot) allow(ctx context.Context, chat int64) bool {
	b.mu.Lock()
	bu := b.budgets[chat]
	if bu == nil {
		bu = &budget{}
		b.budgets[chat] = bu
	}
	ok, warn := bu.take(b.cfg.Clock.Mono())
	b.mu.Unlock()
	if !ok {
		b.cfg.Log.Emit(bot.LevelWarn, EventBudget)
		if warn {
			b.reply(ctx, chat, b.tx(chat).fill("slow_down"))
		}
	}
	return ok
}

// stranger tells a private chat that is not listed its id, at most once in ten minutes, in the
// person's language when the bot has it.
func (b *Bot) stranger(ctx context.Context, m *tgapi.Message) {
	b.mu.Lock()
	tell := b.strangers.tell(m.Chat.ID, b.cfg.Clock.Mono())
	b.mu.Unlock()
	b.cfg.Log.Emit(bot.LevelInfo, EventStranger, bot.Count("told", boolCount(tell)))
	if !tell {
		return
	}
	x, err := LoadTexts(languageOf(m.From.LanguageCode), b.cfg.Name)
	if err != nil {
		x = b.cfg.Texts
	}
	b.reply(ctx, m.Chat.ID, x.fill("not_authorised", "{id}", formatID(m.Chat.ID)))
}

// reply sends text; the outcome is the sender's to log.
func (b *Bot) reply(ctx context.Context, chat int64, text string) {
	_ = b.cfg.Send.SendMessage(ctx, chat, text)
}

// replyKB sends text with inline buttons.
func (b *Bot) replyKB(ctx context.Context, chat int64, text string, kb tgapi.Keyboard) {
	_ = b.cfg.Send.SendKeyboard(ctx, chat, text, kb)
}

func boolCount(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
