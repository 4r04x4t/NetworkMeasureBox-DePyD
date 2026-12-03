// Package general is the daemon of the general build's Telegram bot (package S-11g): the
// nmb-bot.service process on x86-64 and ARM, with its own user and no root. It runs three
// parts side by side until a stop signal:
//
//   - the alert engine of the router bot (internal/bot: nmbd's status record every 15 s,
//     outage start and end, a finished speed test per notify_speed), unchanged;
//   - the command side (internal/bot/chat): a long poll of getUpdates, one worker that answers
//     the owner's commands from nmbd's interfaces;
//   - the daily summary to every listed chat, once a day at SummaryHour local time, while
//     nmbd says the clock is synchronised.
//
// Every message goes through one Paced sender. The token is in the client only.
package general

import (
	"context"
	"os"
	"sync"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/chat"
	"nmb/internal/bot/msg"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/bot/watch"
	"nmb/internal/clock"
)

// API is the Telegram client as the daemon uses it (tgapi.Client).
type API interface {
	GetMe(ctx context.Context) (tgapi.Me, tg.Result)
	GetUpdates(ctx context.Context, offset int64, wait time.Duration) (tgapi.Batch, tg.Result)
	SendMessage(ctx context.Context, chatID int64, text string) tg.Result
	Connected() bool
	Close()
}

// The daemon's times (brief S-11 4.1 point 7, 4.2).
const (
	// PollWait is getUpdates' long-poll timeout.
	PollWait = 30 * time.Second
	// The back-off after a failed poll: 2 s, times 1.5, at most 60 s; after 401 one hour; after
	// 409 one minute.
	backoffFirst     = 2 * time.Second
	backoffMax       = 60 * time.Second
	unauthorizedWait = time.Hour
	conflictWait     = time.Minute
	// workQueue bounds the updates waiting for the worker; more are dropped and counted.
	workQueue = 32
	// SummaryHour is the local hour of the daily summary.
	SummaryHour = 8
	// summaryCheck is how often the summary's time is looked at.
	summaryCheck = time.Minute
)

// Log events of the daemon (codes and counts only).
const (
	EventPoll    = "bot_poll"
	EventBusy    = "bot_busy_dropped"
	EventSummary = "bot_summary"
)

// Deps is everything the daemon uses.
type Deps struct {
	Clock    clock.Clock
	API      API
	Nmbd     chat.Nmbd
	Settings secret.Settings
	Log      *bot.Logger
	Stop     <-chan os.Signal
	// Pace is the sending ceiling (DefaultPace in the product).
	Pace Pace
	// Location is the local zone of the daily summary (time.Local in the product).
	Location *time.Location
	// FreeMemory is handed to the alert engine.
	FreeMemory func()
}

// Run runs the daemon until a stop signal and returns the exit code. The settings must be
// usable (secret.Settings.Usable).
func Run(d Deps) int {
	alertTexts, err := msg.Load(d.Settings.Language, d.Settings.Name)
	if err != nil {
		d.Log.Emit(bot.LevelErr, bot.EventStartFail, bot.Code("reason", "no_texts"))
		return 1
	}
	texts, err := chat.LoadTexts(d.Settings.Language, d.Settings.Name)
	if err != nil {
		d.Log.Emit(bot.LevelErr, bot.EventStartFail, bot.Code("reason", "no_texts"))
		return 1
	}
	send := NewPaced(d.API, d.Clock, d.Pace, d.Log)
	cb := chat.New(chat.Config{Clock: d.Clock, Nmbd: d.Nmbd, Send: send, Texts: texts, Name: d.Settings.Name,
		Owners: d.Settings.ChatIDs, Log: d.Log})
	ctx, cancel := context.WithCancel(context.Background())
	alertStop := make(chan os.Signal, 1)
	var wg sync.WaitGroup
	code := 0
	wg.Add(1)
	go func() {
		defer wg.Done()
		status := func(ctx context.Context) (watch.Snapshot, bool) {
			s, ok := d.Nmbd.Status(ctx)
			cb.SetClockSynced(ok && s.ClockSynced)
			return s, ok
		}
		code = bot.Run(bot.Config{Clock: d.Clock, Status: status, Sender: send, Texts: alertTexts, Chats: d.Settings.ChatIDs,
			NotifySpeed: d.Settings.NotifySpeed, Log: d.Log, FreeMemory: d.FreeMemory}, alertStop)
		cancel() // a panic of the engine ends the daemon
	}()
	work := make(chan job, workQueue)
	wg.Add(3)
	go func() { defer wg.Done(); poll(ctx, d, cb, work) }()
	go func() { defer wg.Done(); worker(ctx, cb, work) }()
	go func() { defer wg.Done(); summaries(ctx, d, cb, send) }()
	select {
	case <-d.Stop:
	case <-ctx.Done():
	}
	alertStop <- os.Interrupt
	cancel()
	d.API.Close()
	wg.Wait()
	cb.Wait()
	return code
}

// job is one update with its answer's Date header.
type job struct {
	u    tgapi.Update
	date time.Time
}

// poll asks getMe until it works, then polls getUpdates. The offset is set past a batch before
// the batch is handled, so a slow command never delays the next poll and nothing is handled
// twice.
func poll(ctx context.Context, d Deps, cb *chat.Bot, work chan<- job) {
	var back time.Duration
	for ctx.Err() == nil {
		me, r := d.API.GetMe(ctx)
		if r.Outcome == tg.OK {
			cb.SetName(me.Username)
			break
		}
		back = pause(ctx, d, r, back)
	}
	offset, back := int64(0), time.Duration(0)
	for ctx.Err() == nil {
		b, r := d.API.GetUpdates(ctx, offset, PollWait)
		if r.Outcome != tg.OK {
			back = pause(ctx, d, r, back)
			continue
		}
		back = 0
		for _, u := range b.Updates {
			offset = max(offset, u.ID+1)
		}
		for _, u := range b.Updates {
			select {
			case work <- job{u: u, date: b.Date}:
			default:
				d.Log.Emit(bot.LevelWarn, EventBusy)
			}
		}
	}
}

// pause waits after a failed call and returns the back-off step that was used.
func pause(ctx context.Context, d Deps, r tg.Result, back time.Duration) time.Duration {
	if ctx.Err() != nil {
		return back
	}
	d.Log.Emit(bot.LevelWarn, EventPoll, bot.Code("outcome", string(r.Outcome)))
	wait := nextBackoff(back)
	back = wait
	switch r.Outcome {
	case tg.Unauthorized:
		wait = unauthorizedWait
	case tgapi.Conflict:
		wait = conflictWait
	case tg.RateLimited:
		if r.RetryAfter > 0 {
			wait = r.RetryAfter
		}
	}
	_ = d.Clock.Sleep(ctx, wait)
	return back
}

// nextBackoff is the next step: 2 s, then times 1.5, at most 60 s.
func nextBackoff(back time.Duration) time.Duration {
	if back <= 0 {
		return backoffFirst
	}
	return min(back*3/2, backoffMax)
}

// worker answers the updates one after another.
func worker(ctx context.Context, cb *chat.Bot, work <-chan job) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-work:
			cb.Handle(ctx, j.u, j.date)
		}
	}
}

// summaries sends the daily summary once a day at SummaryHour local time, only while nmbd says
// the clock is synchronised (a time from an unset clock is no day). A start after the hour
// does not send that day's summary.
func summaries(ctx context.Context, d Deps, cb *chat.Bot, send *Paced) {
	loc := d.Location
	if loc == nil {
		loc = time.UTC
	}
	day := dayOf(d.Clock.Wall().In(loc))
	if d.Clock.Wall().In(loc).Hour() < SummaryHour {
		day = ""
	}
	t := d.Clock.NewTicker(summaryCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
		now := d.Clock.Wall()
		local := now.In(loc)
		if !cb.ClockSynced() || local.Hour() < SummaryHour || dayOf(local) == day {
			continue
		}
		text, ok := cb.Summary(ctx, now)
		if !ok {
			continue // asked again at the next check
		}
		day = dayOf(local)
		d.Log.Emit(bot.LevelInfo, EventSummary, bot.Count("chats", int64(len(d.Settings.ChatIDs))))
		for _, id := range d.Settings.ChatIDs {
			send.SendMessage(ctx, id, text)
		}
	}
}

func dayOf(t time.Time) string { return t.Format(time.DateOnly) }
