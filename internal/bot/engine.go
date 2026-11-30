// Package bot is the Telegram bot's daemon loop on the router (package RT-BOT-1, step a: brief
// 5.3 to 5.5): every 15 s it asks nmbd for its status record, turns changes into events, and
// sends the waiting events to the listed chats when that cannot disturb measuring: the clock
// is set, the line is not down, no speed test runs, its own rate limit and back-off allow it.
// It listens on nothing, takes no command (step b) and writes no file.
//
// The engine is a state machine stepped by Tick; every wait is a comparison on the daemon's
// monotonic clock, so one goroutine does all of it and a test steps it exactly.
package bot

import (
	"context"
	"time"

	"nmb/internal/bot/msg"
	"nmb/internal/bot/queue"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/watch"
	"nmb/internal/clock"
)

// The loop's times and limits (brief 5.3, 5.5; B-R15, B-R16, B-R18).
const (
	// TickPeriod is how often the loop looks whether something is due.
	TickPeriod = time.Second
	// PollEvery is the least time between two status calls to nmbd.
	PollEvery = 15 * time.Second
	// ChatGap is the least time between two requests for one chat.
	ChatGap = 3 * time.Second
	// BucketSize and RefillEvery are the rate limit of all chats together: 10 messages at
	// once, one more every 6 minutes (20 in a first hour, 10 an hour after that).
	BucketSize  = 10
	RefillEvery = 6 * time.Minute
	// The back-off after a failed request: 2 s, times 1.5, at most 60 s (KF-0168).
	BackoffFirst = 2 * time.Second
	BackoffMax   = 60 * time.Second
	backoffNum   = 3
	backoffDen   = 2
	// UnauthorizedWait: after a 401 the bot asks once an hour only.
	UnauthorizedWait = time.Hour
	// IdleClose: the connection is closed after this long without a request.
	IdleClose = 30 * time.Second
)

// State codes of the bot_state line (brief 5.3). waiting_status is this package's addition for
// the case the brief's list does not name: no fresh record of nmbd's.
const (
	StateOK            = "ok"
	StateWaitingStatus = "waiting_status"
	StateWaitingClock  = "waiting_clock"
	StateWaitingLine   = "waiting_line"
	StateOffline       = "offline"
	StateUntrusted     = "tls_untrusted"
	StateUnauthorized  = "unauthorized"
	StateRateLimited   = "rate_limited"
)

// Reasons of the bot_dropped line.
const (
	DropQueueFull   = "queue_full"
	DropTooOld      = "too_old"
	DropChatRefused = "chat_refused"
	DropTooLong     = "too_long"
)

// Sender is the Telegram client as the engine uses it (tg.Client).
type Sender interface {
	SendMessage(ctx context.Context, chatID int64, text string) tg.Result
	Connected() bool
	Close()
}

// Config is everything the engine uses.
type Config struct {
	Clock clock.Clock
	// Status asks nmbd for its record; ok false: no fresh record, nothing is concluded.
	Status func(ctx context.Context) (snap watch.Snapshot, ok bool)
	Sender Sender
	Texts  *msg.Texts
	// Chats are the listed chat ids; NotifySpeed is the secret file's notify_speed.
	Chats       []int64
	NotifySpeed string
	Log         *Logger
	// FreeMemory asks the runtime to give memory back after the connection was closed.
	FreeMemory func()
}

// Engine is the bot's state.
type Engine struct {
	cfg     Config
	watcher *watch.Watcher
	queue   *queue.Queue

	polled   bool
	nextPoll clock.Mono
	snap     watch.Snapshot
	snapOK   bool

	bucket     int
	refilled   clock.Mono
	lastSend   map[int64]clock.Mono
	backoff    time.Duration // the last back-off step; 0: none
	notBefore  clock.Mono    // no request before this
	waiting    bool          // notBefore is set
	lastActive clock.Mono
	state      string
	sent       int64
	dropped    map[string]int64 // by reason, since the start
}

// NewEngine makes an engine with a full bucket.
func NewEngine(cfg Config) *Engine {
	return &Engine{cfg: cfg, watcher: watch.New(cfg.NotifySpeed), queue: queue.New(cfg.Chats), bucket: BucketSize,
		refilled: cfg.Clock.Mono(), lastSend: map[int64]clock.Mono{}, dropped: map[string]int64{}}
}

// Sent is how many messages Telegram took.
func (e *Engine) Sent() int64 { return e.sent }

// Waiting is how many events wait.
func (e *Engine) Waiting() int { return e.queue.Len() }

// State is the last state code written.
func (e *Engine) State() string { return e.state }

// Tick does what is due now: at most one status call and at most one request.
func (e *Engine) Tick(ctx context.Context) {
	now := e.cfg.Clock.Mono()
	if !e.polled || !now.Before(e.nextPoll) {
		e.poll(ctx, now)
	}
	e.drop(DropTooOld, e.queue.Expire(now))
	e.refill(now)
	e.send(ctx, now)
	e.idle(e.cfg.Clock.Mono())
}

// poll asks nmbd and queues the events of what changed.
func (e *Engine) poll(ctx context.Context, now clock.Mono) {
	e.polled, e.nextPoll = true, now.Add(PollEvery)
	snap, ok := e.cfg.Status(ctx)
	e.snapOK = ok
	if !ok {
		return // no answer, a stale record, another boot: the watch state is kept
	}
	e.snap = snap
	dropped := 0
	for _, ev := range e.watcher.Observe(snap) {
		dropped += e.queue.Push(ev, now)
	}
	e.drop(DropQueueFull, dropped)
}

// refill adds one message to the bucket for every RefillEvery that passed while it was not full.
func (e *Engine) refill(now clock.Mono) {
	if e.bucket >= BucketSize {
		e.refilled = now
		return
	}
	for e.bucket < BucketSize && now.Sub(e.refilled) >= RefillEvery {
		e.bucket++
		e.refilled = e.refilled.Add(RefillEvery)
	}
}

// gate is the state that keeps the bot from sending, or "" when it may.
func (e *Engine) gate() string {
	switch {
	case !e.snapOK:
		return StateWaitingStatus
	case !e.snap.ClockSynced:
		return StateWaitingClock // certificate dates need the clock (B-R20)
	case e.snap.Line == watch.LineDown:
		return StateWaitingLine
	}
	return ""
}

// send makes at most one request: the head of the queue to its next chat.
func (e *Engine) send(ctx context.Context, now clock.Mono) {
	if g := e.gate(); g != "" {
		e.setState(g)
		return
	}
	held := e.waiting && now.Before(e.notBefore)
	if !held && e.wasWaiting() {
		e.setState(StateOK)
	}
	ev, chat, ok := e.queue.Head()
	if !ok || held || e.snap.SpeedRunning { // measuring first: no request while a speed test runs (B-R18)
		return
	}
	if !e.allowed(chat, now) {
		return
	}
	text := e.cfg.Texts.Event(ev)
	if text == "" || len(text) > msg.MaxBytes {
		e.queue.Done()
		e.drop(DropTooLong, 1)
		return
	}
	res := e.cfg.Sender.SendMessage(ctx, chat, text)
	after := e.cfg.Clock.Mono()
	e.lastSend[chat], e.lastActive = after, after
	e.outcome(res, after)
}

// wasWaiting: the state written last is none or one of the waiting ones.
func (e *Engine) wasWaiting() bool {
	return e.state == "" || e.state == StateWaitingStatus || e.state == StateWaitingClock || e.state == StateWaitingLine
}

// allowed is the bot's own rate limit (B-R16): a message in the bucket, and 3 s since the last
// request for this chat.
func (e *Engine) allowed(chat int64, now clock.Mono) bool {
	if e.bucket == 0 {
		e.queue.Merge() // more than 3 outage ends that wait for the bucket become one message
		return false
	}
	last, sentBefore := e.lastSend[chat]
	return !sentBefore || now.Sub(last) >= ChatGap
}

// outcome acts on the answer to a request.
func (e *Engine) outcome(res tg.Result, now clock.Mono) {
	switch res.Outcome {
	case tg.OK:
		e.queue.Done()
		e.bucket--
		e.sent++
		e.backoff, e.waiting = 0, false
		e.setState(StateOK)
		e.cfg.Log.Emit(LevelInfo, EventSent, Count("count", e.sent))
	case tg.ChatRefused:
		e.queue.Done() // this chat's copy is dropped; the other chats still get theirs
		e.backoff, e.waiting = 0, false
		e.drop(DropChatRefused, 1)
	case tg.TooLong:
		e.queue.Done()
		e.drop(DropTooLong, 1)
	case tg.Unauthorized:
		e.notBefore, e.waiting = now.Add(UnauthorizedWait), true
		e.setState(StateUnauthorized)
	case tg.RateLimited:
		e.wait(now, res.RetryAfter)
		e.setState(StateRateLimited)
	case tg.Untrusted:
		e.wait(now, 0)
		e.setState(StateUntrusted)
	default: // offline, a bad answer, a server error: the message stays and is sent again
		e.wait(now, 0)
		e.setState(StateOffline)
	}
}

// wait sets the next back-off step: 2 s, then times 1.5 up to 60 s; Telegram's own wait when
// that is longer.
func (e *Engine) wait(now clock.Mono, retryAfter time.Duration) {
	if e.backoff == 0 {
		e.backoff = BackoffFirst
	} else {
		e.backoff = min(e.backoff*backoffNum/backoffDen, BackoffMax)
	}
	e.notBefore, e.waiting = now.Add(max(e.backoff, retryAfter)), true
}

// idle closes a connection that had no request for IdleClose and gives its memory back.
func (e *Engine) idle(now clock.Mono) {
	if e.cfg.Sender.Connected() && now.Sub(e.lastActive) >= IdleClose {
		e.cfg.Sender.Close()
		if e.cfg.FreeMemory != nil {
			e.cfg.FreeMemory()
		}
	}
}

// setState writes the bot_state line when the state changes.
func (e *Engine) setState(state string) {
	if state == e.state {
		return
	}
	e.state = state
	level := LevelInfo
	if state == StateUntrusted || state == StateUnauthorized {
		level = LevelWarn
	}
	e.cfg.Log.Emit(level, EventState, Code("state", state))
}

// drop counts dropped events; the line carries the count of its reason since the start.
func (e *Engine) drop(reason string, n int) {
	if n > 0 {
		e.dropped[reason] += int64(n)
		e.cfg.Log.Emit(LevelWarn, EventDropped, Code("reason", reason), Count("count", e.dropped[reason]))
	}
}

// Dropped is how many events were dropped for reason since the start.
func (e *Engine) Dropped(reason string) int64 { return e.dropped[reason] }
